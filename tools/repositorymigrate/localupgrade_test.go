// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func createLocalUpgradeTestRepository(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := sst.CreateLocalRepository(dir, "local@example.test", "Local", true)
	require.NoError(t, err)
	st := repo.OpenStage(sst.DefaultTriplexMode)
	g := st.CreateNamedGraph(sst.IRI("urn:uuid:50000000-0000-4000-8000-000000001624"))
	g.CreateIRINode("n").AddStatement(g.CreateIRINode("p"), sst.String("value"))
	_, _, err = st.Commit(context.Background(), "local fixture", sst.DefaultBranch)
	require.NoError(t, err)
	st.Close()
	require.NoError(t, repo.Close())
	return dir
}

func TestLocalUpgradeCommand(t *testing.T) {
	dir := createLocalUpgradeTestRepository(t)
	// Local operations must not try to use remote credentials or contact OIDC.
	t.Setenv("SST_OIDC_REALM_URL", "invalid-auth-url")
	var out, stderr bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{"upgrade", "plan", "--local", dir}, &out, &stderr))
	var plan map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &plan))
	require.Equal(t, "1", plan["namedGraphRevisions"])
	out.Reset()
	require.NoError(t, Run(context.Background(), []string{"upgrade", "start", "--local", dir}, &out, &stderr))
	decoder := json.NewDecoder(&out)
	var last map[string]any
	for {
		var item map[string]any
		err := decoder.Decode(&item)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		last = item
	}
	require.Equal(t, "completed", last["state"])
	require.Contains(t, stderr.String(), "waiting for completion")
	id := last["jobId"].(string)
	out.Reset()
	require.NoError(t, Run(context.Background(), []string{"upgrade", "status", "--local", dir, "--job", id}, &out, &stderr))
	require.NoError(t, json.Unmarshal(out.Bytes(), &last))
	require.Equal(t, id, last["jobId"])
	require.Equal(t, "completed", last["state"])
	repo, err := OpenLocalUpgradeRepository(dir)
	require.NoError(t, err)
	defer repo.Close()
	report, err := repo.CheckIntegrity(context.Background(), sst.RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid)
}

func TestLocalUpgradeCommandRejectsAmbiguousTargets(t *testing.T) {
	for _, args := range [][]string{
		{"upgrade", "start"},
		{"upgrade", "start", "--local", "unused", "--server", "unused:443"},
		{"upgrade", "start", "--local", "unused", "--repo", "other"},
	} {
		var out bytes.Buffer
		require.Error(t, Run(context.Background(), args, &out, &out))
	}
}

func TestLocalUpgradeDoesNotCreateMissingDatabase(t *testing.T) {
	dir := t.TempDir()
	_, err := OpenLocalUpgradeRepository(dir)
	require.Error(t, err)
	_, err = os.Stat(filepath.Join(dir, "bbolt.db"))
	require.True(t, os.IsNotExist(err))
}

func TestLocalUpgradeReportsFileInUse(t *testing.T) {
	dir := createLocalUpgradeTestRepository(t)
	repo, err := OpenLocalUpgradeRepository(dir)
	require.NoError(t, err)
	defer repo.Close()
	_, err = OpenLocalUpgradeRepository(dir)
	require.ErrorContains(t, err, "Repository is in use")
}

func TestLocalUpgradeDoesNotInitializeEmptyDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bbolt.db")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err := OpenLocalUpgradeRepository(dir)
	require.ErrorContains(t, err, "bbolt.db is empty")
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Zero(t, info.Size())
}
