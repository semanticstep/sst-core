// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/repositorymigrate"
	"go.etcd.io/bbolt"
)

// An explicit fallback carries its original source through analysis and migration.
// Changing the Explorer's selected Repository cannot redirect that operation.
func (s *explorerServer) prepareMigrationSource(ctx context.Context, request migrationRequest) (source, display string, cleanup func(), err error) {
	if request.UpgradeFallback {
		dir, err := repositorymigrate.LocalUpgradeDirectory(request.Source)
		if err != nil {
			return "", "", nil, err
		}
		s.localUpgrades.mu.Lock()
		defer s.localUpgrades.mu.Unlock()
		if s.localUpgrades.closed || s.localUpgrades.sessions[localUpgradeKey(dir)] != nil {
			return "", "", nil, fmt.Errorf("local Repository upgrade is running or the Explorer is shutting down")
		}
		if err := repositorymigrate.CheckLocalHistoryUpgradeSupport(ctx, dir); !sst.IsRepositoryUpgradeHistoryUnsupported(err) {
			if err == nil {
				err = fmt.Errorf("history-preserving upgrade is supported; Snapshot fallback is not available")
			}
			return "", "", nil, err
		}
		path := filepath.Join(dir, "bbolt.db")
		db, err := bbolt.Open(path, 0o400, &bbolt.Options{ReadOnly: true, Timeout: 2 * time.Second})
		if err != nil {
			return "", "", nil, err
		}
		defer db.Close()
		source, cleanup, err := copyMigrationDatabase(db)
		return source, path, cleanup, err
	}
	if request.Source != "" {
		return "", "", nil, fmt.Errorf("an explicit source requires an upgrade fallback request")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.mode == "" || s.isRemote || s.db == nil || s.upgradePending {
		return "", "", nil, fmt.Errorf("Snapshot migration requires an available Local Repository")
	}
	source, cleanup, err = copyMigrationDatabase(s.db)
	return source, s.dbPath, cleanup, err
}
