// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
)

// VerificationReport summarizes the public API checks performed on a migrated Repository.
type VerificationReport struct {
	DatasetsChecked int
	BranchesChecked int
	HistoryEntries  int
	WritableCommit  sst.Hash
}

// VerifyMigratedRepository verifies storage integrity and the public Repository APIs.
// The write test is performed on a temporary copy and never modifies repositoryDirectory.
func VerifyMigratedRepository(
	ctx context.Context,
	repositoryDirectory string,
	branch string,
	expectedCommit sst.Hash,
) (VerificationReport, error) {
	report, err := verifyReadableRepository(ctx, repositoryDirectory, branch, expectedCommit)
	if err != nil {
		return VerificationReport{}, err
	}
	writableCommit, err := verifyWritableRepositoryCopy(ctx, repositoryDirectory)
	if err != nil {
		return VerificationReport{}, err
	}
	report.WritableCommit = writableCommit
	return report, nil
}

func verifyReadableRepository(ctx context.Context, repositoryDirectory, branch string, expectedCommit sst.Hash) (VerificationReport, error) {
	return verifyReadableDatasetSnapshots(ctx, repositoryDirectory, branch, map[sst.IRI]sst.Hash{"": expectedCommit}, nil)
}

func verifyMigratedDatasetSnapshots(ctx context.Context, directory, branch string, commits map[sst.IRI]sst.Hash, revisions map[sst.IRI]map[sst.IRI]sst.Hash) (VerificationReport, error) {
	report, err := verifyReadableDatasetSnapshots(ctx, directory, branch, commits, revisions)
	if err != nil {
		return report, err
	}
	report.WritableCommit, err = verifyWritableRepositoryCopy(ctx, directory)
	return report, err
}

func verifyReadableDatasetSnapshots(ctx context.Context, repositoryDirectory, branch string, expected map[sst.IRI]sst.Hash, revisions map[sst.IRI]map[sst.IRI]sst.Hash) (result VerificationReport, returnErr error) {
	repo, err := sst.OpenLocalRepository(repositoryDirectory, "migration-verification@example.com", "Migration verification")
	if err != nil {
		return result, fmt.Errorf("API readable: open migrated Repository: %w", err)
	}
	defer func() {
		if err := repo.Close(); returnErr == nil {
			returnErr = err
		}
	}()
	integrity, err := repo.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{Level: sst.RepositoryIntegrityCore})
	if err != nil {
		return result, err
	}
	if !integrity.Valid {
		return result, fmt.Errorf("storage valid: integrity check reported %d issues", len(integrity.Issues))
	}
	datasetIRIs, err := repo.Datasets(ctx)
	if err != nil {
		return result, err
	}
	for _, iri := range datasetIRIs {
		dataset, err := repo.Dataset(ctx, iri)
		if err != nil {
			return result, err
		}
		branches, err := dataset.Branches(ctx)
		if err != nil {
			return result, err
		}
		commit, selected := expected[iri]
		if !selected {
			commit, selected = expected[""] // Compatibility with the single-Commit verifier.
		}
		if !selected {
			// Imported-only Datasets retain revisions but acquire no new Branch.
			if len(branches) != 0 {
				return result, fmt.Errorf("API readable: unexpected Branch for imported-only Dataset %s", iri)
			}
			continue
		}
		if len(branches) != 1 || branches[branch] != commit {
			return result, fmt.Errorf("API readable: Dataset %s Branch %q does not point to its Snapshot Commit %s", iri, branch, commit)
		}
		stage, err := dataset.CheckoutBranch(ctx, branch, sst.DefaultTriplexMode)
		if err != nil {
			return result, fmt.Errorf("API readable: checkout Dataset %s: %w", iri, err)
		}
		if members := revisions[iri]; members != nil {
			valid := len(stage.NamedGraphs()) == len(members)
			for graphIRI, hash := range members {
				graph := stage.NamedGraph(graphIRI)
				valid = valid && graph != nil && graph.Info().NamedGraphRevision == hash
			}
			if !valid {
				_ = closeMigrationStage(stage)
				return result, fmt.Errorf("API readable: Dataset %s Snapshot dependency revisions changed", iri)
			}
		}
		_ = closeMigrationStage(stage)
		// Other Snapshots can reference this Dataset too; inspect the selected
		// Branch's own history rather than ordering all migration-created tips.
		page, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{Starts: []sst.Hash{commit}, PageSize: 1000})
		if err != nil {
			return result, err
		}
		if len(page.Entries) != 1 || page.Entries[0].Commit != commit || len(page.Entries[0].ParentCommits) != 0 {
			return result, fmt.Errorf("API readable: Dataset %s does not have a parentless Snapshot Commit", iri)
		}
		result.DatasetsChecked++
		result.BranchesChecked++
		result.HistoryEntries += len(page.Entries)
	}
	if _, legacy := expected[""]; !legacy && result.DatasetsChecked != len(expected) {
		return result, fmt.Errorf("API readable: a selected Dataset Snapshot is missing")
	}
	return result, nil
}

func verifyWritableRepositoryCopy(ctx context.Context, repositoryDirectory string) (commit sst.Hash, returnErr error) {
	temporaryRoot, err := os.MkdirTemp("", "sst-migration-verification-")
	if err != nil {
		return commit, fmt.Errorf("API writable: create temporary directory: %w", err)
	}
	defer os.RemoveAll(temporaryRoot)
	copyDirectory := filepath.Join(temporaryRoot, "repository")
	if err := copyRepositoryDirectory(repositoryDirectory, copyDirectory); err != nil {
		return commit, fmt.Errorf("API writable: copy migrated Repository: %w", err)
	}

	repo, err := sst.OpenLocalRepository(copyDirectory, "migration-verification@example.com", "Migration verification")
	if err != nil {
		return commit, fmt.Errorf("API writable: open Repository copy: %w", err)
	}
	defer func() {
		if err := repo.Close(); returnErr == nil && err != nil {
			returnErr = fmt.Errorf("API writable: close Repository copy: %w", err)
		}
	}()

	verificationIRI := sst.IRI("urn:uuid:" + uuid.NewString())
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	stage.CreateNamedGraph(verificationIRI)
	commit, _, err = stage.Commit(ctx, "Post-migration API verification", "migration-verification")
	if err != nil {
		return commit, fmt.Errorf("API writable: Commit a verification Dataset: %w", err)
	}
	dataset, err := repo.Dataset(ctx, verificationIRI)
	if err != nil {
		return commit, fmt.Errorf("API writable: reopen verification Dataset: %w", err)
	}
	checkout, err := dataset.CheckoutBranch(ctx, "migration-verification", sst.DefaultTriplexMode)
	if err != nil {
		return commit, fmt.Errorf("API writable: checkout verification Commit: %w", err)
	}
	_ = closeMigrationStage(checkout)
	page, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 10})
	if err != nil {
		return commit, fmt.Errorf("API writable: read verification history: %w", err)
	}
	if len(page.Entries) != 1 || page.Entries[0].Commit != commit {
		return commit, fmt.Errorf("API writable: verification Commit is absent from Dataset history")
	}
	return commit, nil
}

func copyRepositoryDirectory(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			_ = input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		inputCloseErr := input.Close()
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if inputCloseErr != nil {
			return inputCloseErr
		}
		return closeErr
	})
}
