// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type scriptedInquiryStream struct {
	inquiries []*bboltproto.DatasetInquiry
	sent      []*bboltproto.DatasetObject
}

func (s *scriptedInquiryStream) Recv() (*bboltproto.DatasetInquiry, error) {
	if len(s.inquiries) == 0 {
		return nil, io.EOF
	}
	inq := s.inquiries[0]
	s.inquiries = s.inquiries[1:]
	return inq, nil
}

func (s *scriptedInquiryStream) Send(obj *bboltproto.DatasetObject) error {
	s.sent = append(s.sent, obj)
	return nil
}

func wantDatasetInquiry(dsID uuid.UUID, repoName string) *bboltproto.DatasetInquiry {
	return &bboltproto.DatasetInquiry{
		Inq: &bboltproto.DatasetInquiry_WantDatasetNoCommitParents{
			WantDatasetNoCommitParents: &bboltproto.RefName{
				DatasetId: &bboltproto.RefName_DatasetUuid{DatasetUuid: dsID[:]},
				RefName:   &bboltproto.RefName_Branch{Branch: DefaultBranch},
			},
		},
		RepoName: repoName,
	}
}

func repositoryWithDataset(t *testing.T) (Repository, uuid.UUID, Hash) {
	t.Helper()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	dsID := uuid.New()
	stage := repo.OpenStage(DefaultTriplexMode)
	stage.CreateNamedGraph(IRI(dsID.URN())).CreateIRINode("n")
	commitID, _, err := stage.Commit(context.Background(), "one dataset", DefaultBranch)
	require.NoError(t, err)
	return repo, dsID, commitID
}

func sendObjectsWithin(t *testing.T, s *datasetObjectSender, dss *datasetServiceServer) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.sendObjects(context.Background(), dss, nil) }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("sendObjects did not return")
		return nil
	}
}

// The first inquiry is answered from the repository it names, not the one the sender started with.
func TestSendObjectsAnswersFromTheNamedRepository(t *testing.T) {
	initial, _, _ := repositoryWithDataset(t)
	named, dsID, commitID := repositoryWithDataset(t)
	stream := &scriptedInquiryStream{inquiries: []*bboltproto.DatasetInquiry{wantDatasetInquiry(dsID, "")}}
	s, err := newDatasetObjectSender(initial, stream)
	require.NoError(t, err)

	require.NoError(t, sendObjectsWithin(t, s, &datasetServiceServer{r: named}))
	last := stream.sent[len(stream.sent)-1].GetWantedDatasetNoCommitParents()
	require.NotNil(t, last)
	require.Equal(t, commitID[:], last.CommitId)
}

func TestSendObjectsFailsForAnUnknownRepository(t *testing.T) {
	repo, dsID, _ := repositoryWithDataset(t)
	stream := &scriptedInquiryStream{inquiries: []*bboltproto.DatasetInquiry{wantDatasetInquiry(dsID, "")}}
	s, err := newDatasetObjectSender(repo, stream)
	require.NoError(t, err)

	require.ErrorIs(t, sendObjectsWithin(t, s, &datasetServiceServer{}), ErrRepoNotFound)
	require.Empty(t, stream.sent)
}

func TestSendObjectsRejectsASecondRepository(t *testing.T) {
	repo, dsID, _ := repositoryWithDataset(t)
	stream := &scriptedInquiryStream{inquiries: []*bboltproto.DatasetInquiry{
		wantDatasetInquiry(dsID, ""), wantDatasetInquiry(dsID, "other"),
	}}
	s, err := newDatasetObjectSender(repo, stream)
	require.NoError(t, err)

	err = sendObjectsWithin(t, s, &datasetServiceServer{r: repo})
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// With per-repository authorization, an inquiry for a Repository the caller has no access to is refused.
func TestSendObjectsChecksAccessToTheNamedRepository(t *testing.T) {
	repo, dsID, _ := repositoryWithDataset(t)
	stream := &scriptedInquiryStream{inquiries: []*bboltproto.DatasetInquiry{wantDatasetInquiry(dsID, "other")}}
	s, err := newDatasetObjectSender(repo, stream)
	require.NoError(t, err)
	dss := &datasetServiceServer{r: repo, repoAccess: repoAccess{
		clientID: "sst", perRepoAuth: true, methodRoles: repositoryMethodRoles,
	}}
	ctx := sstauth.WithPrincipal(context.Background(), &sstauth.Principal{
		Audience: []string{sstauth.PerRepoClientID("sst", "default")},
	})

	done := make(chan error, 1)
	go func() { done <- s.sendObjects(ctx, dss, nil) }()
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("sendObjects did not return")
	}
	require.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	require.Empty(t, stream.sent)
}
