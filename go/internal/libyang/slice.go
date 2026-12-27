// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <libyang/libyang.h>
#include <libyang/hash_table.h>
#include <stdlib.h>
#include <string.h>

// A mark names either a selected subtree or an ancestor needed to connect it.
// Pointers are used only for membership. Traversal always follows source siblings.
struct cam_slice_mark {
    const struct lyd_node *node;
    ly_bool subtree;
};

static ly_bool cam_slice_same(void *a, void *b, ly_bool mod, void *data) {
    return ((struct cam_slice_mark *)a)->node == ((struct cam_slice_mark *)b)->node;
}

static uint32_t cam_slice_hash(const struct lyd_node *node) {
    return lyht_hash((const char *)&node, sizeof node);
}

static LY_ERR cam_slice_mark_path(struct ly_ht *marks, const struct lyd_node *node) {
    struct cam_slice_mark mark = {node, 1};
    while (mark.node) {
        void *stored;
        LY_ERR rc = lyht_insert(marks, &mark, cam_slice_hash(mark.node), &stored);
        if (rc == LY_EEXIST) {
            if (mark.subtree) ((struct cam_slice_mark *)stored)->subtree = 1;
            break;  // this node's ancestors were already marked
        }
        if (rc) return rc;
        mark.node = lyd_parent(mark.node);
        mark.subtree = 0;
    }
    return LY_SUCCESS;
}

static LY_ERR cam_slice_copy(const struct lyd_node *siblings, const struct ly_ht *marks,
        struct lyd_node *parent, struct lyd_node **roots) {
    for (const struct lyd_node *node = siblings; node; node = node->next) {
        const struct ly_ht *child_marks = NULL;  // NULL copies the entire subtree
        if (marks) {
            struct cam_slice_mark key = {node, 0};
            void *stored;
            if (lyht_find(marks, &key, cam_slice_hash(node), &stored)) continue;
            if (!((struct cam_slice_mark *)stored)->subtree) child_marks = marks;
        }
        struct lyd_node *dup;
        // A shallow copy of a list already includes all of its keys.
        LY_ERR rc = lyd_dup_single(node, parent, LYD_DUP_WITH_FLAGS | LYD_DUP_NO_LYDS, &dup);
        if (rc) return rc;
        if (!parent) {
            rc = lyd_insert_sibling(*roots, dup, roots);
            if (rc) {
                lyd_free_tree(dup);
                return rc;
            }
        }
        rc = cam_slice_copy(lyd_child_no_keys(node), child_marks, dup, roots);
        if (rc) return rc;
        dup->flags = node->flags;
        // A connecting container's default flag summarizes its remaining
        // children. An omitted explicit sibling must not affect a slice diff.
        if (child_marks && node->schema && lysc_is_np_cont(node->schema)) {
            dup->flags |= LYD_DEFAULT;
            for (const struct lyd_node *child = lyd_child(dup); child; child = child->next) {
                if (!(child->flags & LYD_DEFAULT)) {
                    dup->flags &= ~LYD_DEFAULT;
                    break;
                }
            }
        }
    }
    return LY_SUCCESS;
}

// The operation that the node is in, also if it is inside anydata there.
static const struct lyd_node *cam_operation(const struct lyd_node *node) {
    while (node && !(node->schema && (node->schema->nodetype & (LYS_RPC | LYS_ACTION)))) node = lyd_parent(node);
    return node;
}

// The sides of the explicit nodes of an operation, or of the implicit ones if
// there are no others.
static uint16_t cam_operation_sides(const struct lyd_node *operation) {
    uint16_t explicit = 0, implicit = 0;
    for (const struct lyd_node *child = lyd_child(operation); child; child = child->next) {
        if (child->schema) *((child->flags & LYD_DEFAULT) ? &implicit : &explicit) |= child->schema->flags;
    }
    return (explicit ? explicit : implicit) & (LYS_IS_INPUT | LYS_IS_OUTPUT);
}

// The defaults of the input belong to a request and those of the output to a
// reply (RFC 7950 sections 7.14.2 and 7.14.3). The caller only decides if the
// operation has no side yet.
static uint32_t cam_implicit_options(const struct lyd_node *tree, uint32_t options) {
    for (const struct lyd_node *root = lyd_first_sibling(tree); root; root = root->next) {
        const struct lyd_node *node;
        LYD_TREE_DFS_BEGIN(root, node) {
            if (cam_operation(node) == node) {
                uint16_t sides = cam_operation_sides(node);
                if (sides == LYS_IS_INPUT) options &= ~LYD_IMPLICIT_OUTPUT;
                if (sides == LYS_IS_OUTPUT) options |= LYD_IMPLICIT_OUTPUT;
                return options;
            }
            LYD_TREE_DFS_END(root, node);
        }
    }
    return options;
}

// Paths do not tell the input of an operation from its output. A request has only
// the input nodes and a reply only the output nodes (RFC 7950 section 6.4.1), so
// a path without a node must be valid for the side that the data have. If they
// have no side or both, one of the sides must accept it: the output is used if
// only the output does.
static ly_bool cam_path_output(const struct lyd_node *tree, const char *path, ly_bool only_output) {
    const struct lyd_node *operation = NULL;
    char *prefix = strdup(path), quote = 0;
    for (char *c = prefix; tree && c && *c && !operation; ++c) {
        if (quote) {
            if (*c == quote) quote = 0;
        } else if (*c == '\'' || *c == '"') {
            quote = *c;
        } else if (*c == '/' && c != prefix) {
            struct lyd_node *match = NULL;
            *c = '\0';
            LY_ERR rc = lyd_find_path(tree, prefix, 0, &match);
            *c = '/';
            if (rc) break;
            operation = cam_operation(match);
        }
    }
    free(prefix);
    uint16_t sides = cam_operation_sides(operation);
    return (sides == LYS_IS_INPUT) || (sides == LYS_IS_OUTPUT) ? sides == LYS_IS_OUTPUT : only_output;
}

// Finds a node of the input first, then of the output. Only the last lookup
// reports errors, because a failed attempt is no error.
static LY_ERR cam_find_path(const struct lyd_node *tree, const char *path, struct lyd_node **match) {
    uint32_t quiet = 0, *options = ly_temp_log_options(&quiet);
    LY_ERR input = lyd_find_path(tree, path, 0, match), output = input;
    ly_bool side = 0, done = !input || (input == LY_ENOTFOUND) || ((input == LY_EINCOMPLETE) && !cam_operation(*match));
    if (!done) {
        output = lyd_find_path(tree, path, 1, match);
        done = !output;
    }
    if (!done) {
        side = cam_path_output(tree, path, (input != LY_EINCOMPLETE) && ((output == LY_EINCOMPLETE) || (output == LY_ENOTFOUND)));
    }
    ly_temp_log_options(options);
    return done ? output : lyd_find_path(tree, path, side, match);
}

// The path of a node can be the one of another node, for example if both sides of
// an operation have a leaf-list, whose entries have a position in the path. A key
// with both kinds of quotes has no path at all, because the quoted strings have
// no escapes (RFC 7950 section 14).
static ly_bool cam_path_finds(const struct lyd_node *tree, const char *path, const struct lyd_node *node) {
    uint32_t quiet = 0, *options = ly_temp_log_options(&quiet);
    struct lyd_node *match = NULL;
    ly_bool found = !lyd_find_path(tree, path, 0, &match) || !lyd_find_path(tree, path, 1, &match);
    ly_temp_log_options(options);
    return found && (match == node);
}

struct cam_slice_steps {
    size_t count;
    size_t predicated;
};

static LY_ERR cam_slice_find_side(const struct ly_ctx *ctx, const struct lyd_node *anchor,
        const char *path, struct cam_slice_steps steps, ly_bool output, struct lyd_node **match,
        ly_bool *operation, const char **problem) {
    // Validate against schema even when there are no data. lys_find_path checks
    // key types and arity, but also accepts lists with NO predicates.
    const struct lysc_node *schema = lys_find_path(ctx, NULL, path, output);
    if (!schema) return LY_EVALID;
    if (lysc_is_dup_inst_list(schema)) {
        *problem = "a keyless list or state leaf-list has no unique key or value predicate";
        return LY_EVALID;
    }
    // Inside anydata or anyxml, lookup restarts at a top-level schema
    // node. Its shorter parent chain cannot describe the requested path.
    size_t required = 0, depth = 0;
    for (; schema; schema = lysc_data_parent(schema)) {
        ++depth;
        if (schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) ++required;
        if (schema->nodetype & (LYS_RPC | LYS_ACTION)) *operation = 1;
    }
    if (depth != steps.count) {
        *problem = "path must not descend into anydata or anyxml";
        return LY_EVALID;
    }
    if (required != steps.predicated) {
        *problem = "each list or leaf-list step requires an instance predicate";
        return LY_EVALID;
    }
    if (!anchor) return LY_SUCCESS;
    LY_ERR rc = lyd_find_path(anchor, path, output, match);
    if (rc == LY_ENOTFOUND || rc == LY_EINCOMPLETE) {
        *match = NULL;  // partial ancestors do not belong to the result
        return LY_SUCCESS;
    }
    return rc;
}

static LY_ERR cam_slice_find(const struct ly_ctx *ctx, const struct lyd_node *anchor,
        const char *path, struct cam_slice_steps steps, struct lyd_node **match, const char **problem) {
    const char *ignored;
    ly_bool operation = 0, side = 0;
    uint32_t quiet = 0, *options = ly_temp_log_options(&quiet);
    LY_ERR input = cam_slice_find_side(ctx, anchor, path, steps, 0, match, &operation, &ignored);
    ly_bool done = !input && (*match || !operation);
    if (!done) {
        LY_ERR output = cam_slice_find_side(ctx, anchor, path, steps, 1, match, &operation, &ignored);
        done = !output && *match;
        if (!done) side = cam_path_output(anchor, path, input && !output);
    }
    ly_temp_log_options(options);
    if (done) return LY_SUCCESS;
    return cam_slice_find_side(ctx, anchor, path, steps, side, match, &operation, problem);
}

static LY_ERR cam_slice(const struct ly_ctx *ctx, const struct lyd_node *tree,
        const char *paths, const struct cam_slice_steps *steps, size_t count, ly_bool all,
        size_t *index, const char **problem, struct lyd_node **out) {
    const struct lyd_node *first = lyd_first_sibling(tree);
    const struct lyd_node *anchor = first;
    while (anchor && !anchor->schema) anchor = anchor->next;
    struct ly_ht *marks = lyht_new(8, sizeof(struct cam_slice_mark), cam_slice_same, NULL, 1);
    if (!marks) return LY_EMEM;

    LY_ERR rc = LY_SUCCESS;
    const char *path = paths;
    for (*index = 0; *index < count; ++*index, path += strlen(path) + 1) {
        if (!strcmp(path, "/")) continue;
        struct lyd_node *match = NULL;
        rc = cam_slice_find(ctx, anchor, path, steps[*index], &match, problem);
        if (rc) break;
        if (!all && match) {
            rc = cam_slice_mark_path(marks, match);
            if (rc) break;
        }
    }
    if (!rc) rc = cam_slice_copy(first, all ? NULL : marks, NULL, out);
    lyht_free(marks, NULL);
    if (rc) {
        lyd_free_all(*out);
        *out = NULL;
    }
    return rc;
}
*/
import "C" //nolint:gocritic // cgo pseudo-import

import (
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"
	"unsafe" //nolint:gocritic // used by C.free
)

// libyang also accepts XPath variables, inequality, and unquoted numbers in
// path predicates. Restrict the lexical form before delegating typed lookup.
const sliceIdentifier = `[A-Za-z_][A-Za-z0-9_.-]*`
const sliceName = `(?:` + sliceIdentifier + `:)?` + sliceIdentifier
const slicePredicate = `\[\s*(?:` + sliceName + `|\.)\s*=\s*(?:'[^']*'|"[^"]*")\s*\]`

var sliceStep = regexp.MustCompile(`^/` + sliceName + `(?:` + slicePredicate + `)*`)

func slicePathSteps(path string) (C.struct_cam_slice_steps, error) {
	var steps C.struct_cam_slice_steps
	if path == "" || strings.IndexByte(path, 0) >= 0 || !utf8.ValidString(path) {
		return steps, fmt.Errorf("invalid absolute instance path %q", path)
	}
	for rest := path; rest != ""; {
		step := sliceStep.FindString(rest)
		if step == "" {
			return steps, fmt.Errorf("invalid absolute instance path %q", path)
		}
		steps.count++
		if strings.Contains(step, "[") {
			steps.predicated++
		}
		rest = rest[len(step):]
	}
	return steps, nil
}

func (t *RawDataTree) findNode(path string) (*C.struct_lyd_node, bool, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, false, ctxErr
	}
	if t.tree == nil {
		return nil, false, nil
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var node *C.struct_lyd_node
	rc := C.cam_find_path(t.tree, cpath, &node) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc == C.LY_ENOTFOUND || rc == C.LY_EINCOMPLETE {
		return nil, false, nil
	}
	if rc != C.LY_SUCCESS {
		return nil, false, lyError(t.ctx, "find path", int(rc))
	}
	if node == nil {
		return nil, false, nil
	}
	return node, true, nil
}

// addDefaults adds the defaults of the side that an operation in the tree has.
func (t *RawDataTree) addDefaults(options uint32) C.LY_ERR {
	options = uint32(C.cam_implicit_options(t.tree, C.uint32_t(options)))
	return C.lyd_new_implicit_all(&t.tree, t.ctx, C.uint32_t(options), nil) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
}

// canonicalPath returns the canonical path of a node that path found, or path if
// the canonical one does not find the node.
func (t *RawDataTree) canonicalPath(path string, node *C.struct_lyd_node) string {
	defer pinToOSThread()()
	canonical := lydPathStd(node)
	if canonical == "" || canonical == path {
		return path
	}
	cpath := C.CString(canonical)
	defer C.free(unsafe.Pointer(cpath))
	if C.cam_path_finds(t.tree, cpath, node) == 0 { //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
		return path
	}
	return canonical
}

// Slice copies selected instance subtrees with their ancestor nodes and keys.
func (t *RawDataTree) Slice(paths []string) (*RawDataTree, error) {
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	ctxErr = t.owner.acquire()
	if ctxErr != nil {
		return nil, ctxErr
	}
	defer t.owner.release()
	defer runtime.KeepAlive(t)
	if len(paths) == 0 {
		return newRawDataTree(nil, t.owner, t.ctx), nil
	}

	var all C.ly_bool
	steps := make([]C.struct_cam_slice_steps, len(paths))
	for i, path := range paths {
		if path == "/" {
			all = 1
			continue
		}
		n, err := slicePathSteps(path)
		if err != nil {
			return nil, err
		}
		steps[i] = n
	}
	cpaths := C.CString(strings.Join(paths, "\x00"))
	defer C.free(unsafe.Pointer(cpaths))
	defer pinToOSThread()()
	var out *C.struct_lyd_node
	var problem *C.char
	var index C.size_t
	rc := C.cam_slice(t.ctx, t.tree, cpaths, &steps[0], C.size_t(len(paths)), all, &index, &problem, &out) //nolint:gocritic // dupSubExpr in the cgo rewrite
	if rc != C.LY_SUCCESS {
		if problem != nil {
			return nil, fmt.Errorf("path %q: %s", paths[index], C.GoString(problem))
		}
		err := lyError(t.ctx, "slice", int(rc))
		if index < C.size_t(len(paths)) {
			return nil, fmt.Errorf("path %q: %w", paths[index], err)
		}
		return nil, err
	}
	return newRawDataTree(out, t.owner, t.ctx), nil
}
