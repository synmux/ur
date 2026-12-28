package api

import (
	"encoding/json"
	"errors"
)

// list is a list in an answer that always has one. It knows whether the list was
// there, because an answer without it would otherwise look like an account that
// has none of what it lists.
type list[Item any] struct {
	items []Item
	found bool
}

// UnmarshalJSON reads the list. URnetwork can send null for an empty one.
func (sent *list[Item]) UnmarshalJSON(contents []byte) error {
	sent.found = true
	return json.Unmarshal(contents, &sent.items)
}

// all returns the items. Without a list, the error names what the answer should
// have said, such as "which devices you have".
func (sent list[Item]) all(what string) ([]Item, error) {
	if !sent.found {
		return nil, errors.New("URnetwork's answer doesn't say " + what)
	}
	return sent.items, nil
}
