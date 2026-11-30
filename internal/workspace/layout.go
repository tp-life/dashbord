package workspace

import "dashbord/internal/store"

// Layout is the arrangement of the cards currently shown: Order lists every visible module in
// display order, Hidden is the subset the user collapsed.
type Layout struct {
	Order  []string `json:"order"`
	Hidden []string `json:"hidden"`
}

func set(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// Arrange applies the saved layout to the visible modules (given in default order): saved
// positions first, then modules the layout does not mention yet (e.g. newly enabled tools).
// Saved IDs that are not visible are skipped.
func Arrange(saved store.WorkbenchLayout, visible []string) Layout {
	vis := set(visible)
	seen := map[string]bool{}
	out := Layout{Order: []string{}, Hidden: []string{}}
	for _, id := range saved.Order {
		if vis[id] && !seen[id] {
			seen[id] = true
			out.Order = append(out.Order, id)
		}
	}
	for _, id := range visible {
		if !seen[id] {
			seen[id] = true
			out.Order = append(out.Order, id)
		}
	}
	hidden := set(saved.Hidden)
	for _, id := range out.Order {
		if hidden[id] {
			out.Hidden = append(out.Hidden, id)
		}
	}
	return out
}

// Merge folds a layout edited in the UI (which only knows the visible modules) into the saved
// one. Known-but-invisible modules (disabled tools) keep their place: each is re-inserted right
// after the module that preceded it in the saved order, so it returns there when re-enabled.
// IDs that are not known at all (removed modules) are dropped.
func Merge(saved store.WorkbenchLayout, edit Layout, visible, known []string) store.WorkbenchLayout {
	vis, kn := set(visible), set(known)

	// Visible part: the edited order, then any visible module the edit omitted.
	order := make([]string, 0, len(known))
	in := map[string]bool{}
	for _, id := range edit.Order {
		if vis[id] && !in[id] {
			in[id] = true
			order = append(order, id)
		}
	}
	for _, id := range Arrange(saved, visible).Order {
		if !in[id] {
			in[id] = true
			order = append(order, id)
		}
	}

	// Re-insert invisible known modules after their saved predecessor.
	leading := 0
	for i, id := range saved.Order {
		if vis[id] || !kn[id] || in[id] {
			continue
		}
		pos := -1
		for j := i - 1; j >= 0 && pos < 0; j-- {
			for k, cur := range order {
				if cur == saved.Order[j] {
					pos = k + 1
					break
				}
			}
		}
		if pos < 0 {
			pos = leading
			leading++
		}
		order = append(order, "")
		copy(order[pos+1:], order[pos:])
		order[pos] = id
		in[id] = true
	}

	hidden := []string{}
	editHidden := set(edit.Hidden)
	for _, id := range order {
		switch {
		case vis[id] && editHidden[id]:
			hidden = append(hidden, id)
		case !vis[id] && contains(saved.Hidden, id):
			hidden = append(hidden, id)
		}
	}
	return store.WorkbenchLayout{Order: order, Hidden: hidden}
}

func contains(list []string, id string) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}
