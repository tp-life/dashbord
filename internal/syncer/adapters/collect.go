package adapters

import (
	"sort"
	"strings"

	"dashbord/internal/store"
	modcollect "github.com/tp-life/dashbord/modules/collect"
)

// NewCollectAdapter delegates to standalone modules/collect's CollectAdapter.
func NewCollectAdapter(st *store.Store) *modcollect.CollectAdapter {
	return modcollect.NewCollectAdapter(st.CollectStore())
}

// Shared set-merge helpers retained for adapters still living in internal/syncer/adapters (e.g. books.go).
func joinSet(ids []string) string {
	c := append([]string(nil), ids...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func splitSet(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func uniqSorted(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func mergeSet(baseSet []string, haveBase bool, local, remote []string) []string {
	loc := make(map[string]bool, len(local))
	for _, v := range local {
		loc[v] = true
	}
	rem := make(map[string]bool, len(remote))
	for _, v := range remote {
		rem[v] = true
	}
	if !haveBase {
		var u []string
		for v := range loc {
			u = append(u, v)
		}
		for v := range rem {
			if !loc[v] {
				u = append(u, v)
			}
		}
		return uniqSorted(u)
	}
	base := make(map[string]bool, len(baseSet))
	for _, v := range baseSet {
		base[v] = true
	}
	out := make(map[string]bool)
	for v := range base {
		if loc[v] && rem[v] {
			out[v] = true
		}
	}
	for v := range loc {
		if !base[v] {
			out[v] = true
		}
	}
	for v := range rem {
		if !base[v] {
			out[v] = true
		}
	}
	res := make([]string, 0, len(out))
	for v := range out {
		res = append(res, v)
	}
	return uniqSorted(res)
}
