// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <stdlib.h>
#include <libyang/libyang.h>

// Print only the requested branch. The native JSON printer knows the module
// boundaries and the RFC 7951 encoding of every list key, including unions.
static LY_ERR cam_parse_at_branch(const struct ly_ctx *ctx, const char *path, size_t steps,
        char **branch, const char **module) {
    const struct lysc_node *target = lys_find_path(ctx, NULL, path, 0);
    if (!target) {
        return LY_EVALID;
    }
    // Lookup can restart at a top-level schema node inside anydata or
    // anyxml. Such a target is missing the outer steps in its parent chain.
    size_t depth = 0;
    for (const struct lysc_node *n = target; n; n = lysc_data_parent(n)) {
        ++depth;
        if ((n->nodetype != LYS_CONTAINER) && ((n->nodetype != LYS_LIST) || (n->flags & LYS_KEYLESS))) {
            return LY_ENOT;
        }
    }

    if (depth != steps) {
        return LY_ENOT;
    }

    struct lyd_node *root = NULL;
    LY_ERR rc = lyd_new_path(NULL, ctx, path, NULL, 0, &root);
    if (rc) {
        return rc;
    }
    *module = target->module->name;
    rc = lyd_print_mem(branch, root, LYD_JSON, LYD_PRINT_SHRINK | LYD_PRINT_EMPTY_CONT);
    lyd_free_all(root);
    return rc;
}

// Parse first with type checking, identify the instance by its typed keys,
// then validate the entire datastore if requested. Keep ownership until all
// three operations have succeeded.
static LY_ERR cam_parse_at_document(const struct ly_ctx *ctx, const char *path,
        uint32_t opts, const char *data, struct lyd_node **result, int *key_mismatch) {
    struct lyd_node *root = NULL;
    LY_ERR rc = lyd_parse_data_mem(ctx, data, LYD_JSON, opts | LYD_PARSE_ONLY, 0, &root);
    if (rc) {
        return rc;
    }
    rc = root && root->schema ? lyd_find_path(root, path, 0, NULL) : LY_ENOTFOUND;
    if ((rc == LY_ENOTFOUND) || (rc == LY_EINCOMPLETE)) {
        *key_mismatch = 1;
    }
    if (!rc && !(opts & LYD_PARSE_ONLY)) {
        rc = lyd_validate_all(&root, ctx, (opts & LYD_PARSE_NO_STATE) ? LYD_VALIDATE_NO_STATE : 0, NULL);
    }
    if (rc) {
        lyd_free_all(root);
    } else {
        *result = root;
    }
    return rc;
}
*/
import "C" //nolint:gocritic // cgo pseudo-import

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
	"unsafe" //nolint:gocritic // cgo pseudo-import
)

// The libyang path API also accepts variables, positional tests and unquoted
// numbers. Restrict its input to exact list key equalities with literal values.
const pathID = `[a-zA-Z_][a-zA-Z0-9_.-]*`
const pathName = `(?:` + pathID + `:)?` + pathID
const pathKey = `\[\s*` + pathName + `\s*=\s*(?:'[^']*'|"[^"]*")\s*\]`

var parseAtStep = regexp.MustCompile(`^/` + pathName + `(?:` + pathKey + `)*`)

// ParseAt parses a JSON object at a container or keyed-list instance.
func (c *RawContext) ParseAt(path string, opts uint32, value []byte) (*RawDataTree, error) {
	defer pinToOSThread()()
	if err := c.acquire(); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return nil, err
	}
	defer c.release()
	defer c.holdSchema()()
	if !utf8.ValidString(path) || strings.IndexByte(path, 0) >= 0 || path == "" {
		return nil, fmt.Errorf("invalid absolute instance path %q", path)
	}
	var steps C.size_t
	for rest := path; rest != ""; {
		step := parseAtStep.FindString(rest)
		if step == "" {
			return nil, fmt.Errorf("invalid absolute instance path %q", path)
		}
		steps++
		rest = rest[len(step):]
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var branch *C.char
	var module *C.char
	rc := C.cam_parse_at_branch(c.ctx, cpath, steps, &branch, &module) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	defer C.free(unsafe.Pointer(branch))
	if rc == C.LY_ENOT {
		return nil, fmt.Errorf("path %q must identify a container or keyed-list entry using only data ancestors", path)
	}
	if rc != C.LY_SUCCESS {
		return nil, lyError(c.ctx, "create parse path", int(rc))
	}
	doc, err := parseAtDocument([]byte(C.GoString(branch)), C.GoString(module), value)
	if err != nil {
		return nil, err
	}
	data := C.CString(string(doc))
	defer C.free(unsafe.Pointer(data))
	var root *C.struct_lyd_node
	var keyMismatch C.int
	rc = C.cam_parse_at_document(c.ctx, cpath, C.uint32_t(opts), data, &root, &keyMismatch) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if keyMismatch != 0 {
		return nil, fmt.Errorf("subtree key does not match the instance path %q", path)
	}
	if rc != C.LY_SUCCESS {
		return nil, lyError(c.ctx, "parse subtree", int(rc))
	}
	// As in ParseData, only config-only validation permits an empty datastore.
	if root == nil && opts&ParseNoState == 0 {
		return nil, errors.New("parse data returned a null tree")
	}
	return newRawDataTree(root, c, c.ctx), nil
}

func parseAtDocument(branch []byte, module string, value []byte) ([]byte, error) {
	// The branch contains only ancestors and their scalar keys. The first
	// object to close is therefore the target, even with braces in a key string.
	d := jsontext.NewDecoder(bytes.NewReader(branch))
	var begin, end int64
	for end == 0 {
		tok, err := d.ReadToken()
		if err != nil {
			return nil, fmt.Errorf("read instance path JSON: %w", err)
		}
		switch tok.Kind() {
		case '{':
			begin = d.InputOffset() - 1
		case '}':
			end = d.InputOffset()
		}
	}
	var out bytes.Buffer
	out.Write(branch[:begin])
	enc := jsontext.NewEncoder(&out)
	err := enc.WriteToken(jsontext.BeginObject)
	if err != nil {
		return nil, err
	}
	supplied := make(map[string]bool)
	if err := copyAtMembers(enc, value, module, supplied, false); err != nil {
		return nil, err
	}
	if err := copyAtMembers(enc, branch[begin:end], module, supplied, true); err != nil {
		return nil, err
	}
	if err := enc.WriteToken(jsontext.EndObject); err != nil {
		return nil, err
	}
	out.Write(branch[end:])
	return out.Bytes(), nil
}

// Copy members in their original order. The path object's only members are
// list keys. A payload may supply one of those keys in its native JSON type.
func copyAtMembers(enc *jsontext.Encoder, obj []byte, module string, supplied map[string]bool, pathKeys bool) error {
	d := jsontext.NewDecoder(bytes.NewReader(obj))
	tok, err := d.ReadToken()
	if errors.Is(err, io.EOF) {
		return errors.New("empty subtree value (expected a JSON object)")
	}
	if err != nil {
		return err
	}
	if tok.Kind() != '{' {
		return fmt.Errorf("expected a JSON object for the subtree")
	}
	for d.PeekKind() != '}' {
		field, err := d.ReadToken()
		if err != nil {
			return err
		}
		name := field.String()
		raw, err := d.ReadValue()
		if err != nil {
			return err
		}
		local := strings.TrimPrefix(name, module+":")
		if supplied[local] {
			if pathKeys {
				continue
			}
			return fmt.Errorf("duplicate subtree member %q", name)
		}
		supplied[local] = true
		if err := enc.WriteToken(jsontext.String(name)); err != nil {
			return err
		}
		if err := enc.WriteValue(raw); err != nil {
			return err
		}
	}
	if _, err := d.ReadToken(); err != nil {
		return err
	}
	if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("unexpected data after subtree object")
	}
	return nil
}
