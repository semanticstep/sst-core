// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/repositorymigrate"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
)

type localUpgradeSession struct {
	repo  sst.Repository
	jobID string
}

// The Explorer, rather than an HTTP request, owns local workers. Closing a page
// or selecting another Repository must not cancel a running local upgrade.
type localUpgradeOwner struct {
	mu       sync.Mutex
	sessions map[string]*localUpgradeSession
	closed   bool
	wg       sync.WaitGroup
}

func localUpgradeKey(dir string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(dir)
	}
	return dir
}

func (s *explorerServer) localSourceMatches(dir string) bool {
	if s.isRemote || s.mode == "" {
		return false
	}
	path := s.source
	if s.dbPath != "" {
		path = filepath.Dir(s.dbPath)
	}
	canonical, err := repositorymigrate.LocalUpgradeDirectory(path)
	return err == nil && localUpgradeKey(canonical) == localUpgradeKey(dir)
}

func (s *explorerServer) releaseLocalBrowser(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.localSourceMatches(dir) {
		return nil
	}
	s.sourceGeneration++
	s.ttl.stop()
	s.branchDiff.clear()
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			return err
		}
		s.db = nil
		s.inspectionMu.Lock()
		s.localInspector, s.localInspectorDB = nil, nil
		s.inspectionMu.Unlock()
	}
	if s.repo != nil {
		if err := s.repo.Close(); err != nil {
			return err
		}
		s.repo = nil
	}
	s.cachedGraph = nil
	s.info = nil
	return nil
}

func (s *explorerServer) restoreLocalBrowser(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.localSourceMatches(dir) || s.db != nil || s.repo != nil {
		return nil
	}
	db, err := bbolt.Open(filepath.Join(dir, "bbolt.db"), 0o400, &bbolt.Options{ReadOnly: true, Timeout: 2 * time.Second})
	if err != nil {
		return fmt.Errorf("restore local Bucket browser: %w", err)
	}
	s.db = db
	s.dbPath = filepath.Join(dir, "bbolt.db")
	s.info = nil
	s.cachedGraph = nil
	s.upgradePending = false
	return nil
}

func (s *explorerServer) callLocalUpgrade(ctx context.Context, action string, request explorerUpgradeRequest) (report proto.Message, returnErr error) {
	dir, err := repositorymigrate.LocalUpgradeDirectory(request.Path)
	if err != nil {
		return nil, err
	}
	owner := &s.localUpgrades
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.closed {
		return nil, fmt.Errorf("Explorer is shutting down")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := localUpgradeKey(dir)
	if session := owner.sessions[key]; session != nil {
		report, err := repositorymigrate.CallLocalUpgrade(ctx, session.repo, action, localUpgradeOptions(request), request.JobID)
		// A completed status response must restore the browser before the UI
		// returns to it. Historical status lookups cannot close an active job.
		current, statusErr := sst.GetRepositoryUpgradeStatus(context.Background(), session.repo, session.jobID)
		if statusErr == nil && current.State != "running" {
			if closeErr := s.finishLocalUpgrade(dir, session); err == nil {
				err = closeErr
			}
		}
		return report, err
	}
	if err := repositorymigrate.CheckLocalHistoryUpgradeSupport(ctx, dir); err != nil {
		return nil, err
	}
	if err := s.releaseLocalBrowser(dir); err != nil {
		return nil, err
	}
	repo, err := repositorymigrate.OpenLocalUpgradeRepository(dir)
	if err != nil {
		_ = s.restoreLocalBrowser(dir)
		return nil, err
	}
	keepOpen := false
	defer func() {
		if keepOpen {
			return
		}
		closeErr := repo.Close()
		restoreErr := s.restoreLocalBrowser(dir)
		if returnErr == nil {
			if closeErr != nil {
				returnErr = closeErr
			} else {
				returnErr = restoreErr
			}
		}
	}()
	report, err = repositorymigrate.CallLocalUpgrade(ctx, repo, action, localUpgradeOptions(request), request.JobID)
	if err != nil {
		return nil, err
	}
	if action == "start" {
		job := report.(*bboltproto.RepositoryUpgradeStatus)
		session := &localUpgradeSession{repo: repo, jobID: job.GetJobId()}
		if owner.sessions == nil {
			owner.sessions = make(map[string]*localUpgradeSession)
		}
		owner.sessions[key] = session
		keepOpen = true
		s.mu.Lock()
		if s.localSourceMatches(dir) {
			s.upgradePending = true
			s.upgradeJobID = job.GetJobId()
		}
		s.mu.Unlock()
		owner.wg.Add(1)
		go s.watchLocalUpgrade(dir, session)
	}
	return report, nil
}

// Caller holds localUpgrades.mu; all acquisition follows owner -> Explorer.
func (s *explorerServer) finishLocalUpgrade(dir string, session *localUpgradeSession) error {
	delete(s.localUpgrades.sessions, localUpgradeKey(dir))
	if err := session.repo.Close(); err != nil {
		return err
	}
	if s.localUpgrades.closed {
		return nil
	}
	return s.restoreLocalBrowser(dir)
}

func (s *explorerServer) watchLocalUpgrade(dir string, session *localUpgradeSession) {
	defer s.localUpgrades.wg.Done()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		s.localUpgrades.mu.Lock()
		if s.localUpgrades.sessions[localUpgradeKey(dir)] != session {
			s.localUpgrades.mu.Unlock()
			return
		}
		job, err := sst.GetRepositoryUpgradeStatus(context.Background(), session.repo, session.jobID)
		if err != nil || job.State != "running" {
			_ = s.finishLocalUpgrade(dir, session)
			s.localUpgrades.mu.Unlock()
			return
		}
		s.localUpgrades.mu.Unlock()
	}
}

func (s *explorerServer) close() {
	s.closeBatchUpgrades()
	s.closeSource()
	s.localUpgrades.mu.Lock()
	s.localUpgrades.closed = true
	for key, session := range s.localUpgrades.sessions {
		_ = session.repo.Close()
		delete(s.localUpgrades.sessions, key)
	}
	s.localUpgrades.mu.Unlock()
	s.localUpgrades.wg.Wait()
}
