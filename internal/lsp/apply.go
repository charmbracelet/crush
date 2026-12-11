package lsp

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/charmbracelet/crush/internal/fsext"
	powernap "github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

// EditPlan is a workspace edit checked against the client's working
// directory, holding the touched files and an open [os.Root] that confines
// every read and write to that directory. Close it when done.
//
// An EditPlan is not safe for concurrent use: the tool call that created it
// owns it, and Prepare, Content, Read and Apply must not run concurrently.
type EditPlan struct {
	edit     protocol.WorkspaceEdit
	encoding powernap.OffsetEncoding
	dir      string
	root     *os.Root
	// names maps each URI in the edit to its root-relative name.
	names map[protocol.DocumentURI]string
	// files are the root-relative names the edit touches, in edit order.
	files []string

	// The edit is computed once, by the first Prepare, so what Apply writes
	// is exactly what Content showed.
	prepared bool
	state    *editState
	err      error
}

// ErrFileChanged reports that a file on disk no longer matches what the edit
// was computed from, so applying it would write something nobody saw.
var ErrFileChanged = errors.New("file changed since the edit was computed")

// PlanEdit checks edit, refusing deletes and paths outside the working
// directory, and returns a plan that reads and applies it inside that
// directory.
func (c *Client) PlanEdit(edit protocol.WorkspaceEdit) (*EditPlan, error) {
	return planEdit(c.root, edit, c.GetOffsetEncoding())
}

func planEdit(dir fsext.Root, edit protocol.WorkspaceEdit, encoding powernap.OffsetEncoding) (*EditPlan, error) {
	p := &EditPlan{
		edit:     edit,
		encoding: encoding,
		dir:      dir.Lexical,
		names:    make(map[protocol.DocumentURI]string),
	}
	add := func(uri protocol.DocumentURI) error {
		if _, ok := p.names[uri]; ok {
			return nil
		}
		path, err := uri.Path()
		if err != nil {
			return err
		}
		if !filepath.IsAbs(path) {
			return fmt.Errorf("workspace edit path %q is not absolute", path)
		}
		// Servers may report physical paths, e.g. /private/var on macOS.
		name, ok := dir.Rel(path)
		if !ok {
			return fmt.Errorf("workspace edit path %q is outside the working directory", path)
		}
		p.names[uri] = name
		if !slices.Contains(p.files, name) {
			p.files = append(p.files, name)
		}
		return nil
	}

	for uri := range edit.Changes {
		if err := add(uri); err != nil {
			return nil, err
		}
	}
	for _, change := range edit.DocumentChanges {
		var uris []protocol.DocumentURI
		switch {
		case change.TextDocumentEdit != nil:
			uris = append(uris, change.TextDocumentEdit.TextDocument.URI)
		case change.CreateFile != nil:
			uris = append(uris, change.CreateFile.URI)
		case change.RenameFile != nil:
			uris = append(uris, change.RenameFile.OldURI, change.RenameFile.NewURI)
		case change.DeleteFile != nil:
			return nil, fmt.Errorf("refusing to delete %s", change.DeleteFile.URI)
		}
		for _, uri := range uris {
			if err := add(uri); err != nil {
				return nil, err
			}
		}
	}

	root, err := os.OpenRoot(dir.Lexical)
	if err != nil {
		return nil, err
	}
	p.root = root
	return p, nil
}

// Files returns the root-relative names of the files the edit touches.
func (p *EditPlan) Files() []string {
	return p.files
}

// Path returns the absolute path of a root-relative name; "." is the
// working directory itself.
func (p *EditPlan) Path(name string) string {
	return filepath.Join(p.dir, name)
}

// Read returns the content a root-relative file had when the edit was
// computed.
func (p *EditPlan) Read(name string) ([]byte, error) {
	if err := p.Prepare(); err != nil {
		return nil, err
	}
	snap, ok := p.state.base[name]
	switch {
	case !ok:
		return nil, fmt.Errorf("%s is not part of the edit", name)
	case !snap.exists:
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return snap.content, nil
}

// Close releases the plan's root.
func (p *EditPlan) Close() error {
	return p.root.Close()
}

// Content returns what a root-relative file the edit edits or creates will
// hold once it is applied, without writing anything.
func (p *EditPlan) Content(name string) ([]byte, error) {
	if err := p.Prepare(); err != nil {
		return nil, err
	}
	if f, ok := p.state.files[name]; ok {
		return f.content, nil
	}
	if p.state.renamed[name] {
		return nil, fmt.Errorf("%s is renamed by the edit", name)
	}
	return p.Read(name)
}

// Prepare checks the edit and computes every file's new content, reading
// each file once. Later calls, and Content, Read and Apply, reuse the result.
//
// It refuses what it cannot compute exactly: an edit that mixes text edits
// with renames, since every write waits until the renames are done; a
// rename whose names the edit touches again; and any operand that is not a
// regular file, such as a directory, symlink or FIFO, or cannot be read.
func (p *EditPlan) Prepare() error {
	if !p.prepared {
		p.state, p.err = p.compute()
		p.prepared = true
	}
	return p.err
}

// Apply writes the contents Prepare computed, so a bad text edit changes
// nothing and what lands is what Content returned.
//
// Before changing anything it checks that every file the edit reads,
// overwrites or moves still holds what the edit was computed from, and
// returns [ErrFileChanged] without changing anything if one does not. It
// then performs the creates and renames in order and writes the contents;
// an I/O error there can leave the earlier of those changes in place. The
// root stays the final guard: no write or rename can leave it.
func (p *EditPlan) Apply() error {
	if err := p.Prepare(); err != nil {
		return err
	}
	if err := p.state.unchanged(); err != nil {
		return err
	}
	for _, op := range p.state.ops {
		if err := op(); err != nil {
			return err
		}
	}
	for _, name := range p.files {
		if f, ok := p.state.files[name]; ok && f.dirty {
			if err := p.root.WriteFile(name, f.content, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// compute checks the edit and walks it in order, returning the resulting
// contents and the create and rename operations that applying it takes.
func (p *EditPlan) compute() (*editState, error) {
	if err := p.checkRenames(); err != nil {
		return nil, err
	}
	s := &editState{
		root:    p.root,
		base:    make(map[string]snapshot),
		files:   make(map[string]*vfile),
		renamed: make(map[string]bool),
	}
	for uri, edits := range p.edit.Changes {
		if err := s.edit(p.names[uri], edits, p.encoding); err != nil {
			return nil, err
		}
	}
	for _, change := range p.edit.DocumentChanges {
		var err error
		switch {
		case change.TextDocumentEdit != nil:
			edits := make([]protocol.TextEdit, len(change.TextDocumentEdit.Edits))
			for i, edit := range change.TextDocumentEdit.Edits {
				if edits[i], err = edit.AsTextEdit(); err != nil {
					return nil, fmt.Errorf("invalid edit type: %w", err)
				}
			}
			err = s.edit(p.names[change.TextDocumentEdit.TextDocument.URI], edits, p.encoding)
		case change.CreateFile != nil:
			err = s.create(p.names[change.CreateFile.URI], change.CreateFile.Options)
		case change.RenameFile != nil:
			c := change.RenameFile
			err = s.rename(p.names[c.OldURI], p.names[c.NewURI], c.Options)
		}
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

// checkRenames refuses renames the plan cannot compute exactly: any next to
// a text edit, whose write would wait until after the rename whichever came
// first, and any whose source or target the edit touches again.
func (p *EditPlan) checkRenames() error {
	uses := make(map[string]int)
	text := len(p.edit.Changes) > 0
	var renames [][2]string
	for _, change := range p.edit.DocumentChanges {
		switch {
		case change.TextDocumentEdit != nil:
			text = true
		case change.CreateFile != nil:
			uses[p.names[change.CreateFile.URI]]++
		case change.RenameFile != nil:
			c := change.RenameFile
			renames = append(renames, [2]string{p.names[c.OldURI], p.names[c.NewURI]})
			uses[p.names[c.OldURI]]++
			uses[p.names[c.NewURI]]++
		}
	}
	if len(renames) > 0 && text {
		return errors.New("refusing a workspace edit that both renames files and edits text")
	}
	for _, r := range renames {
		for _, name := range r {
			if uses[name] > 1 {
				return fmt.Errorf("refusing to rename %s: the edit changes %s more than once", r[0], name)
			}
		}
	}
	return nil
}

// snapshot is what a name held on disk when the edit was computed: nothing,
// or a regular file with content.
type snapshot struct {
	exists  bool
	content []byte
}

// observe returns what name holds on disk now. It refuses anything but a
// regular file without reading it, so a FIFO or device cannot block the
// read, and does not follow a symlink.
func observe(root *os.Root, name string) (snapshot, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return snapshot{}, nil
	}
	if err != nil {
		return snapshot{}, err
	}
	if !info.Mode().IsRegular() {
		return snapshot{}, fmt.Errorf("refusing to change %s: not a regular file", name)
	}
	// Non-blocking, in case a FIFO took the file's place since the Lstat;
	// the identity check then refuses it before anything is read.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return snapshot{}, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return snapshot{}, fmt.Errorf("%s was replaced while being read", name)
	}
	content, err := io.ReadAll(f)
	if err != nil {
		return snapshot{}, err
	}
	return snapshot{exists: true, content: content}, nil
}

// vfile is what an edited or created file will hold once the edit is
// applied.
type vfile struct {
	content []byte
	// dirty marks content that Apply must write.
	dirty bool
}

// editState holds what the edit was computed from and what it produces.
type editState struct {
	root *os.Root
	// base holds what each name held on disk when first touched; Apply
	// checks the disk still matches before changing anything.
	base map[string]snapshot
	// files holds the content of each file the edit edits or creates.
	files map[string]*vfile
	// renamed marks the sources and targets of renames.
	renamed map[string]bool
	// ops are the creates and renames, in edit order.
	ops []func() error
}

// load returns what name held on disk, reading it the first time.
func (s *editState) load(name string) (snapshot, error) {
	if snap, ok := s.base[name]; ok {
		return snap, nil
	}
	snap, err := observe(s.root, name)
	if err != nil {
		return snapshot{}, err
	}
	s.base[name] = snap
	return snap, nil
}

// unchanged returns [ErrFileChanged] if a name the edit was computed from
// now holds something else. Content is compared, not modification times,
// which can miss a quick change.
func (s *editState) unchanged() error {
	for name, want := range s.base {
		got, err := observe(s.root, name)
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrFileChanged, name, err)
		}
		if got.exists != want.exists || !bytes.Equal(got.content, want.content) {
			return fmt.Errorf("%w: %s", ErrFileChanged, name)
		}
	}
	return nil
}

func (s *editState) edit(name string, edits []protocol.TextEdit, encoding powernap.OffsetEncoding) error {
	f, ok := s.files[name]
	if !ok {
		snap, err := s.load(name)
		if err != nil {
			return err
		}
		if !snap.exists {
			return fmt.Errorf("%s: %w", name, fs.ErrNotExist)
		}
		f = &vfile{content: snap.content}
		s.files[name] = f
	}
	content, err := editContent(f.content, edits, encoding)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	f.content = content
	f.dirty = true
	return nil
}

// create queues the operation that creates name, unless an existing file is
// left alone; it refuses to replace a file unless opts allow it.
func (s *editState) create(name string, opts *protocol.CreateFileOptions) error {
	snap, err := s.load(name)
	if err != nil {
		return err
	}
	_, staged := s.files[name]
	flag := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if snap.exists || staged {
		if opts == nil || !opts.Overwrite {
			if opts != nil && opts.IgnoreIfExists {
				return nil
			}
			return fmt.Errorf("create target %s already exists", name)
		}
		flag = os.O_WRONLY | os.O_TRUNC
		if !snap.exists {
			// Created earlier in this edit, so it exists by now.
			flag |= os.O_CREATE
		}
	}
	s.files[name] = &vfile{content: []byte{}}
	s.ops = append(s.ops, func() error {
		f, err := s.root.OpenFile(name, flag, 0o644)
		if err != nil {
			return err
		}
		return f.Close()
	})
	return nil
}

// rename queues the operation that moves the regular file oldName to
// newName, unless an existing target is left alone; it refuses to replace a
// file unless opts allow it.
func (s *editState) rename(oldName, newName string, opts *protocol.RenameFileOptions) error {
	src, err := s.load(oldName)
	if err != nil {
		return err
	}
	if !src.exists {
		return fmt.Errorf("rename source %s does not exist", oldName)
	}
	dst, err := s.load(newName)
	if err != nil {
		return err
	}
	if dst.exists && (opts == nil || !opts.Overwrite) {
		if opts != nil && opts.IgnoreIfExists {
			return nil
		}
		return fmt.Errorf("rename target %s already exists", newName)
	}
	s.renamed[oldName], s.renamed[newName] = true, true
	s.ops = append(s.ops, func() error { return s.root.Rename(oldName, newName) })
	return nil
}
