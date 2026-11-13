package list

import (
	"github.com/sahilm/fuzzy"
)

// FilterableItem is an item that can be filtered via a query.
type FilterableItem interface {
	Item
	// Filter returns the value to be used for filtering.
	Filter() string
}

// MatchSettable is an interface for items that can have their match indexes
// and match score set.
type MatchSettable interface {
	SetMatch(fuzzy.Match)
}

// FilterableList is a list that takes filterable items that can be filtered
// via a settable query.
type FilterableList struct {
	*List
	items []FilterableItem
	query string
}

// NewFilterableList creates a new filterable list.
func NewFilterableList(items ...FilterableItem) *FilterableList {
	f := &FilterableList{
		List:  NewList(),
		items: items,
	}
	f.RegisterRenderCallback(FocusedRenderCallback(f.List))
	f.SetItems(items...)
	return f
}

// SetItems sets the list items and shows those the current query
// matches.
func (f *FilterableList) SetItems(items ...FilterableItem) {
	f.items = items
	f.List.SetItems(f.FilteredItems()...)
}

// AppendItems appends items to the list and shows those the current
// query matches.
func (f *FilterableList) AppendItems(items ...FilterableItem) {
	f.SetItems(append(f.items, items...)...)
}

// PrependItems prepends items to the list and shows those the current
// query matches.
func (f *FilterableList) PrependItems(items ...FilterableItem) {
	f.SetItems(append(items, f.items...)...)
}

// SetFilter sets the filter query and updates the list items.
func (f *FilterableList) SetFilter(q string) {
	f.query = q
	if q == "" {
		// An empty query matches nothing to highlight, so drop the
		// highlights of the last one.
		for _, item := range f.items {
			if ms, ok := item.(MatchSettable); ok {
				ms.SetMatch(fuzzy.Match{})
			}
		}
	}
	f.List.SetItems(f.FilteredItems()...)
	f.ScrollToTop()
}

// FilterableItemsSource is a type that implements [fuzzy.Source] for filtering
// [FilterableItem]s.
type FilterableItemsSource []FilterableItem

// Len returns the length of the source.
func (f FilterableItemsSource) Len() int {
	return len(f)
}

// String returns the string representation of the item at index i.
func (f FilterableItemsSource) String(i int) string {
	return f[i].Filter()
}

// Items returns every item of the list, including the ones the current
// query filters out.
func (f *FilterableList) Items() []FilterableItem {
	return f.items
}

// FilteredItems returns the visible items after filtering.
func (f *FilterableList) FilteredItems() []Item {
	matched := FilterItems(f.query, f.items)
	items := make([]Item, len(matched))
	for i, item := range matched {
		items[i] = item
	}
	return items
}

// FilterItems returns the items that query matches, best match first,
// and sets each one's match. An empty query returns items unchanged.
func FilterItems(query string, items []FilterableItem) []FilterableItem {
	if query == "" {
		return items
	}
	matches := fuzzy.FindFrom(query, FilterableItemsSource(items))
	matched := make([]FilterableItem, len(matches))
	for i, match := range matches {
		item := items[match.Index]
		if ms, ok := item.(MatchSettable); ok {
			ms.SetMatch(match)
		}
		matched[i] = item
	}
	return matched
}
