// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <libyang/libyang.h>
#include <stdlib.h>
#include <string.h>

// Terminated by a zeroed entry. The table and its strings live in C memory
// while libyang parses, including nested imports serviced by this callback.
struct cam_module_source {
	char *name;
	char *text;
	int used;
};

static LY_ERR cam_source_import(const char *name, const char *revision,
		const char *submodule, const char *subrevision, void *data,
		LYS_INFORMAT *format, const char **text, ly_module_imp_data_free_clb *free_text) {
	if (submodule) {
		return LY_ENOTFOUND;
	}
	for (struct cam_module_source *s = data; s->name; s++) {
		if (!strcmp(s->name, name)) {
			// Always supply the corrected module for this name: returning
			// an error would let libyang try the filesystem. Its parser
			// checks the declared revision against any requested pin.
			s->used = 1;
			*format = LYS_IN_YANG;
			*text = s->text;
			*free_text = NULL;
			return LY_SUCCESS;
		}
	}
	return LY_ENOTFOUND;
}

static void cam_set_sources(struct ly_ctx *ctx, struct cam_module_source *sources) {
	ly_ctx_set_module_imp_clb(ctx, sources ? cam_source_import : NULL, sources);
}

static void cam_free_sources(struct cam_module_source *sources) {
	for (struct cam_module_source *s = sources; s->name; s++) {
		free(s->name);
		free(s->text);
	}
	free(sources);
}
*/
import "C" //nolint:gocritic // dupImport false positive: gocritic pairs "C" with "unsafe"

import (
	"errors"
	"fmt"
	"strings"
	"unsafe" //nolint:gocritic // dupImport false positive: gocritic pairs "unsafe" with "C"
)

// ErrUnusedSource means the batch did not consume the corrected module text.
var ErrUnusedSource = errors.New("libyang: unused corrected module source")

// ModuleSource holds the complete corrected YANG module. Revision is the
// newest declared revision date, or empty for a module without revisions.
type ModuleSource struct {
	Name, Revision, Text string
}

// loadWithSources operates exclusively on a new, private context.
func (c *RawContext) loadWithSources(searchPaths, names []string, sources []ModuleSource) error {
	table := (*C.struct_cam_module_source)(C.calloc(C.size_t(len(sources))+1, C.sizeof_struct_cam_module_source))
	if table == nil {
		return errors.New("libyang: could not allocate corrected module sources")
	}
	defer C.cam_free_sources(table)
	entries := unsafe.Slice(table, len(sources))
	seen := make(map[string]bool, len(sources))
	for i, s := range sources {
		if s.Name == "" {
			return errors.New("libyang: corrected module source has an empty name")
		}
		if strings.IndexByte(s.Name, 0) >= 0 || strings.IndexByte(s.Revision, 0) >= 0 || strings.IndexByte(s.Text, 0) >= 0 {
			return fmt.Errorf("corrected module source %q contains a NUL byte", s.Name)
		}
		if seen[s.Name] {
			return fmt.Errorf("duplicate corrected module source %q", s.Name)
		}
		seen[s.Name] = true
		entries[i].name = C.CString(s.Name)
		// Builtins may bypass the callback or cause its parsed text to be
		// discarded in favor of an already-loaded revision.
		if C.ly_ctx_get_module_latest(c.ctx, entries[i].name) != nil {
			return fmt.Errorf("%w: %q is built in", ErrUnusedSource, s.Name)
		}
		entries[i].text = C.CString(s.Text)
	}

	C.cam_set_sources(c.ctx, table)
	defer C.cam_set_sources(c.ctx, nil)
	if err := c.loadAndCompile(searchPaths, names); err != nil {
		return err
	}
	for i, s := range sources {
		if entries[i].used == 0 {
			return fmt.Errorf("%w: %q", ErrUnusedSource, s.Name)
		}
		// Unpinned requests only check the name during parsing. Verify the
		// source identity against the module libyang actually retained.
		module := C.ly_ctx_get_module_latest(c.ctx, entries[i].name)
		if module == nil {
			return fmt.Errorf("%w: %q was not retained", ErrUnusedSource, s.Name)
		}
		if module.filepath != nil {
			return fmt.Errorf("%w: %q was loaded from disk", ErrUnusedSource, s.Name)
		}
		if revision := C.GoString(module.revision); revision != s.Revision {
			return fmt.Errorf("corrected module %q declares revision %q, expected %q", s.Name, revision, s.Revision)
		}
	}
	c.freeze()
	return nil
}
