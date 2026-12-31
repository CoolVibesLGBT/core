package views

import (
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
)

// sharedFS hides the tenants directory, so one tenant's templates are neither
// visible to the others nor able to break them.
type sharedFS struct{ fs.FS }

func (s sharedFS) Open(name string) (fs.File, error) {
	if name == tenantsDirectory || strings.HasPrefix(name, tenantsDirectory+"/") {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if name != "." {
		return s.FS.Open(name)
	}
	entries, err := s.ReadDir(name)
	if err != nil {
		return nil, err
	}
	return openDirectory(s.FS, name, entries)
}

func (s sharedFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(s.FS, name)
	if name == "." {
		entries = slices.DeleteFunc(entries, func(entry fs.DirEntry) bool { return entry.Name() == tenantsDirectory })
	}
	return entries, err
}

// overlayFS serves each file from the first layer that has it and merges
// directory listings.
type overlayFS []fs.FS

func (o overlayFS) Open(name string) (fs.File, error) {
	for _, layer := range o {
		info, err := fs.Stat(layer, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return layer.Open(name)
		}
		entries, err := o.ReadDir(name)
		if err != nil {
			return nil, err
		}
		return openDirectory(layer, name, entries)
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func (o overlayFS) ReadDir(name string) ([]fs.DirEntry, error) {
	var merged []fs.DirEntry
	seen := make(map[string]bool)
	for _, layer := range o {
		entries, err := fs.ReadDir(layer, name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, entry := range entries {
			if !seen[entry.Name()] {
				seen[entry.Name()] = true
				merged = append(merged, entry)
			}
		}
	}
	slices.SortFunc(merged, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return merged, nil
}

// directory is an open directory with a replaced listing.
type directory struct {
	fs.File
	entries []fs.DirEntry
}

func openDirectory(files fs.FS, name string, entries []fs.DirEntry) (fs.File, error) {
	file, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	return &directory{File: file, entries: entries}, nil
}

func (d *directory) ReadDir(n int) ([]fs.DirEntry, error) {
	if n > 0 && len(d.entries) == 0 {
		return nil, io.EOF
	}
	if n <= 0 || n > len(d.entries) {
		n = len(d.entries)
	}
	page := d.entries[:n]
	d.entries = d.entries[n:]
	return page, nil
}
