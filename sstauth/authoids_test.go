// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sstauth

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/bleveproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRepoNameFromRequest(t *testing.T) {
	tests := []struct {
		name     string
		req      any
		expected string
	}{
		{
			name:     "SetBranchRequest with repo name",
			req:      &bboltproto.SetBranchRequest{RepoName: "sales"},
			expected: "sales",
		},
		{
			name:     "ListDatasetsRequest with repo name",
			req:      &bboltproto.ListDatasetsRequest{RepoName: "engineering"},
			expected: "engineering",
		},
		{
			name:     "SearchRequest with repo name",
			req:      &bleveproto.SearchRequest{RepoName: "marketing"},
			expected: "marketing",
		},
		{
			name:     "empty repo name falls back to default",
			req:      &bboltproto.SetBranchRequest{RepoName: ""},
			expected: "default",
		},
		{
			name:     "request without RepoName falls back to default",
			req:      &bboltproto.GetBranchesResponse{},
			expected: "default",
		},
		{
			name:     "nil request falls back to default",
			req:      nil,
			expected: "default",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, RepoNameFromRequest(tt.req))
		})
	}
}

func TestAccessModeForClientID(t *testing.T) {
	claims := KCClaims{
		ResourceAccess: map[string]struct {
			Roles []string `json:"roles"`
		}{
			"grpc://example.com#sales": {Roles: []string{"ReadWrite"}},
			"grpc://example.com#hr":    {Roles: []string{"ReadOnly"}},
			"grpc://example.com#admin": {Roles: []string{"Admin"}},
		},
	}

	tests := []struct {
		clientID string
		expected AccessMode
	}{
		{"grpc://example.com#sales", AccessMode_ReadWrite},
		{"grpc://example.com#hr", AccessMode_ReadOnly},
		{"grpc://example.com#admin", AccessMode_Admin},
		{"grpc://example.com#unknown", AccessMode_None},
	}

	for _, tt := range tests {
		t.Run(tt.clientID, func(t *testing.T) {
			assert.Equal(t, tt.expected, AccessModeForClientID(claims, tt.clientID))
		})
	}
}

func TestCheckRepoAccess(t *testing.T) {
	methodRoles := map[string]AccessMode{
		"/sst.repository.DatasetService/SetBranch":  AccessMode_ReadWrite,
		"/sst.repository.DatasetService/GetDataset": AccessMode_ReadOnly,
	}

	superClientID := "grpc://example.com"
	repoURL := superClientID + "#sales"

	tests := []struct {
		name           string
		claims         KCClaims
		audience       []string
		repoURL        string
		fullMethod     string
		useSuperClient bool
		expectErr      bool
	}{
		{
			name:       "read access on read method allowed",
			claims:     KCClaims{ResourceAccess: resourceAccessFor("grpc://example.com#sales", "ReadOnly")},
			audience:   []string{"grpc://example.com#sales"},
			repoURL:    repoURL,
			fullMethod: "/sst.repository.DatasetService/GetDataset",
			expectErr:  false,
		},
		{
			name:       "read access on write method denied",
			claims:     KCClaims{ResourceAccess: resourceAccessFor("grpc://example.com#sales", "ReadOnly")},
			audience:   []string{"grpc://example.com#sales"},
			repoURL:    repoURL,
			fullMethod: "/sst.repository.DatasetService/SetBranch",
			expectErr:  true,
		},
		{
			name:       "write access on write method allowed",
			claims:     KCClaims{ResourceAccess: resourceAccessFor("grpc://example.com#sales", "ReadWrite")},
			audience:   []string{"grpc://example.com#sales"},
			repoURL:    repoURL,
			fullMethod: "/sst.repository.DatasetService/SetBranch",
			expectErr:  false,
		},
		{
			name:       "wrong repo client denied",
			claims:     KCClaims{ResourceAccess: resourceAccessFor("grpc://example.com#hr", "ReadWrite")},
			audience:   []string{"grpc://example.com#hr"},
			repoURL:    repoURL,
			fullMethod: "/sst.repository.DatasetService/SetBranch",
			expectErr:  true,
		},
		{
			name:           "super client method uses super client ID",
			claims:         KCClaims{ResourceAccess: resourceAccessFor("grpc://example.com", "SuperAdmin")},
			audience:       []string{"grpc://example.com"},
			repoURL:        repoURL,
			fullMethod:     "/sst.repository.RepoManagerService/ListRepos",
			useSuperClient: true,
			expectErr:      false,
		},
		{
			name:       "missing repo audience denied",
			claims:     KCClaims{ResourceAccess: resourceAccessFor("grpc://example.com#sales", "ReadWrite")},
			audience:   []string{"grpc://example.com"},
			repoURL:    repoURL,
			fullMethod: "/sst.repository.DatasetService/SetBranch",
			expectErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := WithPrincipal(context.Background(), &Principal{Claims: tt.claims, Audience: tt.audience})
			err := CheckRepoAccess(ctx, tt.repoURL, tt.fullMethod, methodRoles, superClientID, tt.useSuperClient)
			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestCheckRepoAccessMissingPrincipal(t *testing.T) {
	err := CheckRepoAccess(
		context.Background(),
		"grpc://example.com#sales",
		"/sst.repository.DatasetService/GetDataset",
		map[string]AccessMode{"/sst.repository.DatasetService/GetDataset": AccessMode_ReadOnly},
		"grpc://example.com",
		false,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing principal")
}

func TestRepositoryAccessModeInheritance(t *testing.T) {
	const super = "grpc://example.com"
	const repo = super + "#sales"
	tests := []struct {
		name     string
		roleID   string
		roles    []string
		audience []string
		target   string
		inherit  bool
		mode     AccessMode
		denied   bool
	}{
		{"disabled", super, []string{"super_admin"}, []string{super}, repo, false, AccessMode_None, true},
		{"enabled", super, []string{"Admin", "super_admin"}, []string{super}, repo, true, AccessMode_Admin, false},
		{"missing super audience", super, []string{"SuperAdmin"}, []string{repo}, repo, true, AccessMode_None, false},
		{"foreign super role", "grpc://other", []string{"SuperAdmin"}, []string{super}, repo, true, AccessMode_None, true},
		{"foreign target", super, []string{"SuperAdmin"}, []string{super}, "grpc://other#sales", true, AccessMode_None, true},
		{"super Admin is not inherited", super, []string{"Admin"}, []string{super}, repo, true, AccessMode_None, true},
		{"child SuperAdmin stays local", repo, []string{"SuperAdmin"}, []string{repo}, super + "#hr", true, AccessMode_None, true},
		{"explicit child role", repo, []string{"ReadOnly"}, []string{repo}, repo, true, AccessMode_ReadOnly, false},
		{"explicit higher child mode", repo, []string{"SuperAdmin"}, []string{repo}, repo, true, AccessMode_SuperAdmin, false},
		{"super management mode retained", super, []string{"SuperAdmin"}, []string{super}, super, true, AccessMode_SuperAdmin, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims := KCClaims{ResourceAccess: resourceAccessFor(tt.roleID, tt.roles...)}
			mode, err := RepositoryAccessMode(claims, tt.audience, super, tt.target, tt.inherit)
			if tt.denied {
				require.Equal(t, codes.PermissionDenied, status.Code(err))
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.mode, mode)
			}
		})
	}
}

func TestCheckRepoAccessInheritanceCapsAtAdmin(t *testing.T) {
	const super = "grpc://example.com"
	ctx := WithPrincipal(context.Background(), &Principal{
		Claims: KCClaims{ResourceAccess: resourceAccessFor(super, "super_admin")}, Audience: []string{super},
	})
	methodRoles := map[string]AccessMode{"admin": AccessMode_Admin, "super": AccessMode_SuperAdmin}
	require.NoError(t, CheckRepoAccess(ctx, super+"#sales", "admin", methodRoles, super, false, true))
	require.Equal(t, codes.PermissionDenied, status.Code(CheckRepoAccess(ctx, super+"#sales", "super", methodRoles, super, false, true)))
	require.Equal(t, codes.PermissionDenied, status.Code(CheckRepoAccess(ctx, super+"#sales", "admin", methodRoles, super, false)))
}

func resourceAccessFor(clientID string, roles ...string) map[string]struct {
	Roles []string `json:"roles"`
} {
	return map[string]struct {
		Roles []string `json:"roles"`
	}{
		clientID: {Roles: roles},
	}
}
