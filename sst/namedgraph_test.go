// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewLocalNamedGraph(t *testing.T) {
	baseIRI := "http://test.example.com/"
	newUUID := uuid.NewSHA1(uuid.NameSpaceURL, ([]byte)(baseIRI))
	exampleGraph := namedGraph{
		baseIRI: baseIRI,
		flags: namedGraphFlags{
			isReferenced: false,
			modified:     true,
		},
		stage:                 nil,
		id:                    newUUID,
		stringNodes:           map[string]*ibNodeString{},
		uuidNodes:             map[uuid.UUID]*ibNodeUuid{},
		triplexStorage:        []triplex{},
		triplexKinds:          []uint{},
		directImports:         map[uuid.UUID]*namedGraph{},
		isImportedBy:          map[uuid.UUID]*namedGraph{},
		checkedOutCommits:     []Hash{},
		checkedOutNGRevisions: []Hash{},
		checkedOutDSRevisions: []Hash{},
	}
	type args struct {
		stage   *stage
		baseURI string
	}
	tests := []struct {
		name      string
		args      args
		want      *namedGraph
		assertion assert.ErrorAssertionFunc
	}{
		{
			name: "sample NamedGraph",
			args: args{
				stage:   nil,
				baseURI: "http://test.example.com/",
			},
			want:      &exampleGraph,
			assertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newNamedGraphIRI(tt.args.stage, IRI(tt.args.baseURI), false)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewReferencedGraph(t *testing.T) {
	baseIRI := "http://test.example.com/"
	newUUID := uuid.NewSHA1(uuid.NameSpaceURL, ([]byte)(baseIRI))
	exampleGraph := namedGraph{
		baseIRI: baseIRI,
		flags: namedGraphFlags{
			isReferenced: true,
			modified:     false,
		},
		stage:                 nil,
		id:                    newUUID,
		stringNodes:           map[string]*ibNodeString{},
		uuidNodes:             map[uuid.UUID]*ibNodeUuid{},
		triplexStorage:        []triplex{},
		triplexKinds:          []uint{},
		directImports:         map[uuid.UUID]*namedGraph{},
		isImportedBy:          map[uuid.UUID]*namedGraph{},
		checkedOutCommits:     []Hash{},
		checkedOutNGRevisions: []Hash{},
		checkedOutDSRevisions: []Hash{},
	}
	type args struct {
		stage   *stage
		baseURI string
	}
	tests := []struct {
		name      string
		args      args
		want      *namedGraph
		assertion assert.ErrorAssertionFunc
	}{
		{
			name: "sample NamedGraph",
			args: args{
				stage:   nil,
				baseURI: "http://test.example.com/",
			},
			want:      &exampleGraph,
			assertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newNamedGraphIRI(tt.args.stage, IRI(tt.args.baseURI), true)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReferencedGraph_Base(t *testing.T) {
	type fields struct {
		ng       namedGraph
		stage    *stage
		subjects map[string]*ibNodeString
	}
	baseIRI, err := NewIRI("http://test.example.com/")
	assert.NoError(t, err)
	tests := []struct {
		name   string
		fields fields
		want   IRI
	}{
		{
			name: "sample NamedGraph",
			fields: fields{
				ng: namedGraph{
					baseIRI: "http://test.example.com/",
					flags: namedGraphFlags{
						isReferenced: true,
					},
				},
				stage:    nil,
				subjects: map[string]*ibNodeString{},
			},
			want: baseIRI,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &tt.fields.ng
			assert.Equal(t, tt.want, g.IRI())
		})
	}
}

func TestReferencedGraph_subjectWithFragment(t *testing.T) {
	type fields struct {
		stage    *stage
		subjects map[string]*ibNodeString
	}
	type args struct {
		fragment string
	}
	tests := []struct {
		name      string
		fields    fields
		args      args
		want      *ibNode
		assertion assert.ErrorAssertionFunc
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &namedGraph{
				stage:       tt.fields.stage,
				stringNodes: tt.fields.subjects,
			}
			got := g.GetIRINodeByFragment(tt.args.fragment)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReferencedGraph_forSubjects(t *testing.T) {
	type fields struct {
		stage    *stage
		subjects map[string]*ibNodeString
	}
	type args struct {
		c func(*ibNode) error
	}
	tests := []struct {
		name      string
		fields    fields
		args      args
		assertion assert.ErrorAssertionFunc
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &namedGraph{
				stage:       tt.fields.stage,
				stringNodes: tt.fields.subjects,
			}
			tt.assertion(t, g.forIRINodes(tt.args.c))
		})
	}
}

func TestNamedGraph_LinkToRepository(t *testing.T) {
	t.Run("new dataset has no parent history", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		ng := st.CreateNamedGraph(IRI("http://example.com/new")).(*namedGraph)

		err = ng.LinkToRepository(context.TODO(), repo, DefaultBranch)
		require.NoError(t, err)

		assert.Equal(t, repo, st.repo)
		assert.Empty(t, ng.checkedOutCommits)
		assert.Empty(t, ng.checkedOutNGRevisions)
		assert.Empty(t, ng.checkedOutDSRevisions)
	})

	t.Run("nil repository returns error", func(t *testing.T) {
		st := OpenStage(DefaultTriplexMode).(*stage)
		ng := st.CreateNamedGraph(IRI("http://example.com/ng")).(*namedGraph)
		err := ng.LinkToRepository(context.TODO(), nil, DefaultBranch)
		assert.ErrorIs(t, err, ErrRepositoryNotFound)
	})

	t.Run("empty branch returns error", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		ng := st.CreateNamedGraph(IRI("http://example.com/ng")).(*namedGraph)
		err = ng.LinkToRepository(context.TODO(), repo, "")
		assert.ErrorIs(t, err, ErrEmptyBranchName)
	})

	t.Run("referenced graph returns error", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		local := st.CreateNamedGraph(IRI("http://example.com/local"))
		ref := st.referencedGraphByURI("http://example.com/ref")
		_ = local

		err = ref.LinkToRepository(context.TODO(), repo, DefaultBranch)
		assert.ErrorIs(t, err, ErrReferencedNamedGraphCannotBeLinked)
	})

	t.Run("already linked graph returns error", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := repo.OpenStage(DefaultTriplexMode).(*stage)
		ng := st.CreateNamedGraph(IRI("http://example.com/ng")).(*namedGraph)
		ng.checkedOutCommits = []Hash{{1, 2, 3}}

		err = ng.LinkToRepository(context.TODO(), repo, DefaultBranch)
		assert.ErrorIs(t, err, ErrNamedGraphAlreadyLinked)
	})

	t.Run("stage linked to different repo returns error", func(t *testing.T) {
		repoDir1 := filepath.Join(t.TempDir(), "repo1")
		repo1, err := CreateLocalRepository(repoDir1, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo1.Close()

		repoDir2 := filepath.Join(t.TempDir(), "repo2")
		repo2, err := CreateLocalRepository(repoDir2, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo2.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		st.repo = repo1
		ng := st.CreateNamedGraph(IRI("http://example.com/ng")).(*namedGraph)

		err = ng.LinkToRepository(context.TODO(), repo2, DefaultBranch)
		assert.ErrorIs(t, err, ErrStagesRepositoryMismatch)
	})

	t.Run("deleted graph returns error", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		ng := st.CreateNamedGraph(IRI("http://example.com/ng")).(*namedGraph)
		ng.flags.deleted = true

		err = ng.LinkToRepository(context.TODO(), repo, DefaultBranch)
		assert.ErrorIs(t, err, ErrNamedGraphAlreadyDeleted)
	})
}

func TestReferencedGraph_createSubject(t *testing.T) {
	type fields struct {
		subjects map[string]*ibNodeString
	}
	type args struct {
		fragment string
	}
	tests := []struct {
		name      string
		fields    fields
		args      args
		want      *ibNode
		assertion assert.ErrorAssertionFunc
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &namedGraph{
				stringNodes: tt.fields.subjects,
			}
			got, err := g.createIRIStringNode(tt.args.fragment)
			tt.assertion(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNamedGraphInfo_CachedRevisionFollowsChangesInOtherGraphs(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	defer st.Close()
	a := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000021").URN())).(*namedGraph)
	b := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000022").URN())).(*namedGraph)
	c := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000023").URN())).(*namedGraph)
	c.CreateIRINode("own").AddStatement(c.CreateIRINode("p"), String("c"))
	shared := b.CreateIRINode("shared")
	a.CreateIRINode("user").AddStatement(a.CreateIRINode("uses"), shared)
	require.NoError(t, a.AddImport(b))
	require.NoError(t, a.AddImport(c))

	serialised := func(g *namedGraph) Hash {
		var buf bytes.Buffer
		require.NoError(t, g.SstWrite(&buf))
		return sha256.Sum256(buf.Bytes())
	}
	requireCurrent := func() {
		t.Helper()
		for _, g := range []*namedGraph{a, b, c} {
			require.Equal(t, serialised(g), g.Info().NamedGraphRevision, g.IRI())
		}
	}

	requireCurrent()
	cached, _ := a.currentNGRevisionCache.Load().(*ngRevisionCacheEntry)
	require.NotNil(t, cached)
	_ = a.Info()
	require.Same(t, cached, a.currentNGRevisionCache.Load().(*ngRevisionCacheEntry), "an unchanged Stage reuses the revision")

	before := serialised(a)
	c.MoveIBNode(shared, "shared")
	require.NotEqual(t, before, serialised(a), "A serialises the moved node under its new NamedGraph")
	requireCurrent()

	a.GetIRINodeByFragment("user").AddStatement(a.CreateIRINode("note"), String("changed"))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for _, g := range []*namedGraph{a, b, c} {
				_ = g.Info()
			}
		})
	}
	wg.Wait()
	requireCurrent()

	a.GetIRINodeByFragment("user").ForDelete(func(_ int, _, predicate IBNode, _ Term) bool {
		_ = a.Info()
		return predicate.Fragment() == "note"
	})
	requireCurrent()
}

func TestNamedGraphInfo_CachedRevisionBelongsToItsStage(t *testing.T) {
	from := OpenStage(DefaultTriplexMode).(*stage)
	g := from.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000031").URN())).(*namedGraph)
	g.CreateIRINode("s").AddStatement(g.CreateIRINode("p"), String("o"))
	_ = g.Info()
	cached, _ := g.currentNGRevisionCache.Load().(*ngRevisionCacheEntry)
	require.NotNil(t, cached)

	to := OpenStage(DefaultTriplexMode).(*stage)
	defer to.Close()
	_, err := to.MoveAndMerge(context.TODO(), from)
	require.NoError(t, err)
	require.Same(t, g, to.NamedGraph(g.IRI()))
	require.True(t, g.IsModified())
	to.modificationCount = cached.modificationCount

	_ = g.Info()
	require.NotSame(t, cached, g.currentNGRevisionCache.Load().(*ngRevisionCacheEntry), "an equal count in another Stage does not validate the entry")
}

func TestNamedGraphInfo_CachedSstContentLastsUntilAChange(t *testing.T) {
	written := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000032").URN()))
	written.CreateIRINode("s").AddStatement(written.CreateIRINode("p"), String("o"))
	var content bytes.Buffer
	require.NoError(t, written.SstWrite(&content))
	read, err := SstRead(bufio.NewReader(bytes.NewReader(content.Bytes())), DefaultTriplexMode)
	require.NoError(t, err)
	g := read.(*namedGraph)

	g.cacheSstContent(content.Bytes())
	require.Equal(t, content.Bytes(), g.cachedSstContent())
	require.Equal(t, Hash(sha256.Sum256(content.Bytes())), g.currentNGRevision())

	g.CreateIRINode("t").AddStatement(g.GetIRINodeByFragment("p"), String("changed"))
	require.Nil(t, g.cachedSstContent(), "a change ends the cached content")
	require.NotEqual(t, Hash(sha256.Sum256(content.Bytes())), g.currentNGRevision())
}
