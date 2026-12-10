// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package utils

import (
	"runtime/debug"

	_ "github.com/semanticstep/sst-ontologies"
)

const (
	sstCoreModule       = "github.com/semanticstep/sst-core"
	sstOntologiesModule = "github.com/semanticstep/sst-ontologies"
)

// SSTCoreVersion returns the sst-core module version from build info.
func SSTCoreVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return "unknown"
	}
	if info.Main.Path == sstCoreModule {
		if v := moduleVersion(&info.Main); v != "" {
			return v
		}
	}
	return dependencyModuleVersion(info, sstCoreModule)
}

// SSTOntologiesVersion returns the sst-ontologies module version from build info.
func SSTOntologiesVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info == nil {
		return "unknown"
	}
	return dependencyModuleVersion(info, sstOntologiesModule)
}

func dependencyModuleVersion(info *debug.BuildInfo, path string) string {
	for _, dep := range info.Deps {
		if dep != nil && dep.Path == path {
			if v := moduleVersion(dep); v != "" {
				return v
			}
		}
	}
	return "unknown"
}

func moduleVersion(m *debug.Module) string {
	if m == nil {
		return ""
	}
	if m.Replace != nil {
		return m.Replace.Version
	}
	return m.Version
}
