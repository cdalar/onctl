package backlog

import (
	"context"
	"slices"
)

// Store is where a backlog is kept: a file on this machine (File).
// Update loads it, lets fn change it and keeps the result; fn returning
// an error keeps nothing.
type Store interface {
	Load(ctx context.Context) (*Backlog, error)
	Update(ctx context.Context, fn func(q *Backlog) error) error
}

// File is the backlog kept in the file at its path.
type File string

func (f File) Load(context.Context) (*Backlog, error) { return Load(string(f)) }

func (f File) Update(_ context.Context, fn func(q *Backlog) error) error {
	return Update(string(f), fn)
}

var _ Store = File("")

func cloneItem(it *Item) *Item {
	c := *it
	c.Runs = slices.Clone(it.Runs)
	c.Reruns = slices.Clone(it.Reruns)
	c.Updates = slices.Clone(it.Updates)
	return &c
}
