package workspace

import (
	"strings"

	wbworkspace "github.com/tp-life/dashbord/pkg/workbench/workspace"
)

// Re-export the kernel workspace layout types and pure Merge/Arrange algorithms so flagship
// Dashbord and pkg/workbench/workspace share a single implementation.
const (
	PluginBlockPrefix    = wbworkspace.PluginBlockPrefix
	ConnectorBlockPrefix = wbworkspace.ConnectorBlockPrefix
)

type Layout = wbworkspace.Layout

var (
	ValidSpan = wbworkspace.ValidSpan
	Arrange   = wbworkspace.Arrange
	Merge     = wbworkspace.Merge
)

func isPluginBlock(id string) bool {
	return (strings.HasPrefix(id, PluginBlockPrefix) && len(id) > len(PluginBlockPrefix)) ||
		(strings.HasPrefix(id, ConnectorBlockPrefix) && len(id) > len(ConnectorBlockPrefix))
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func contains(list []string, id string) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}
