// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <libyang/libyang.h>

// Of the engine: the side that a child of an operation is in, 0 if an opaque
// node does not tell it.
uint16_t cam_node_side(const struct lyd_node *node);

static ly_bool cam_is_operation(const struct lyd_node *node) {
    return node && node->schema && (node->schema->nodetype & (LYS_RPC | LYS_ACTION));
}

static ly_bool cam_has_both_sides(const struct lyd_node *operation) {
    uint16_t sides = 0;
    if (!cam_is_operation(operation)) return 0;
    for (const struct lyd_node *child = lyd_child(operation); child; child = child->next) {
        sides |= cam_node_side(child);
    }
    return sides == (LYS_IS_INPUT | LYS_IS_OUTPUT);
}

// Whether the operation of a new node has nodes of the other side than output
// tells.
static ly_bool cam_has_other_side(const struct lyd_node *added, ly_bool output) {
    if (!cam_is_operation(lyd_parent(added))) return 0;
    for (const struct lyd_node *node = lyd_first_sibling(added); node; node = node->next) {
        if (cam_node_side(node) & (output ? LYS_IS_INPUT : LYS_IS_OUTPUT)) return 1;
    }
    return 0;
}

static ly_bool cam_any_node(const struct lyd_node *tree, ly_bool (*test)(const struct lyd_node *)) {
    for (const struct lyd_node *root = lyd_first_sibling(tree); root; root = root->next) {
        const struct lyd_node *node;
        LYD_TREE_DFS_BEGIN(root, node) {
            if (test(node)) return 1;
            LYD_TREE_DFS_END(root, node);
        }
    }
    return 0;
}

// Merges source, or applies it as a diff, to a copy of the tree.
static LY_ERR cam_try_change(const struct lyd_node *tree, const struct lyd_node *source, ly_bool diff, ly_bool *both) {
    struct lyd_node *copy = NULL;
    if (!cam_any_node(tree, cam_is_operation)) return LY_SUCCESS;
    LY_ERR rc = lyd_dup_siblings(lyd_first_sibling(tree), NULL, LYD_DUP_RECURSIVE | LYD_DUP_WITH_FLAGS, &copy);
    if (!rc) rc = diff ? lyd_diff_apply_all(&copy, source) : lyd_merge_siblings(&copy, source, 0);
    *both = !rc && cam_any_node(copy, cam_has_both_sides);
    lyd_free_all(copy);
    return rc;
}
*/
import "C" //nolint:gocritic // cgo pseudo-import

import "errors"

// A request has only the input nodes of an operation and a reply only the output
// nodes, so no change may lead to a tree with both.
var errBothSides = errors.New("an operation cannot have nodes of its input and of its output (RFC 7950 section 6.4.1)")

// refuseOtherSide removes a node that NewPath added if its operation had nodes
// of the other side.
func refuseOtherSide(node *C.struct_lyd_node, options uint32) error {
	var output C.ly_bool
	if options&NewPathOutput != 0 {
		output = 1
	}
	if node == nil || C.cam_has_other_side(node, output) == 0 {
		return nil
	}
	C.lyd_free_tree(node)
	return errBothSides
}

// checkSides reports an error if a merge of source, or source applied as a diff,
// would fail or give an operation nodes of both sides. The tree does not change.
// It has no effect for a tree without operations.
func (t *RawDataTree) checkSides(op string, source *C.struct_lyd_node, diff bool) error {
	var isDiff, both C.ly_bool
	if diff {
		isDiff = 1
	}
	if rc := C.cam_try_change(t.tree, source, isDiff, &both); rc != C.LY_SUCCESS { //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
		return lyError(t.ctx, op, int(rc))
	}
	if both != 0 {
		return errBothSides
	}
	return nil
}
