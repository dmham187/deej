package deej

import "sort"

// keys returns the names of all audio sessions currently known (lowercase), sorted. The settings page
// offers them as mapping targets (ADR-0009)
func (m *sessionMap) keys() []string {
	m.lock.Lock()
	defer m.lock.Unlock()

	keys := make([]string, 0, len(m.m))
	for key := range m.m {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	return keys
}
