package store

import (
	"encoding/json"
	"fmt"
	"slices"
)

// sortedKeys returns the keys of set, sorted.
func sortedKeys[V any](set map[string]V) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// encodeList returns items as a JSON array, and no items as [].
func encodeList[T any](items []T) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("encode list: %w", err)
	}
	return string(raw), nil
}

// decodeList reads a JSON array stored by encodeList. An empty array reads back nil, as an empty section does.
func decodeList[T any](stored string) ([]T, error) {
	var items []T
	if err := json.Unmarshal([]byte(stored), &items); err != nil {
		return nil, fmt.Errorf("decode list: %w", err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	return items, nil
}

// mapInOrder converts items in order. No items map to nil, so an empty section reads back nil.
func mapInOrder[S, T any](items []S, convert func(S) T) []T {
	if len(items) == 0 {
		return nil
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		out = append(out, convert(item))
	}
	return out
}

// convertInOrder converts items in order, as mapInOrder does, and stops at the first conversion error.
func convertInOrder[S, T any](items []S, convert func(S) (T, error)) ([]T, error) {
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		converted, err := convert(item)
		if err != nil {
			return nil, err
		}
		out = append(out, converted)
	}
	return out, nil
}

// boolInt returns the stored form of a flag: 1 for true, 0 for false.
func boolInt(flag bool) int64 {
	if flag {
		return 1
	}
	return 0
}
