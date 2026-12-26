// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <libyang/libyang.h>

// Detached children have no data parent but still have a schema parent.
// Leave these, extension data, opaque nodes and operations to the full diff.
static int cam_merge_data_root(const struct lyd_node *n, const struct ly_ctx *ctx) {
    return !n->parent && n->schema && !n->schema->parent && n->schema->module &&
        n->schema->module->ctx == ctx && !(n->flags & LYD_EXT) &&
        (n->schema->nodetype & (LYS_CONTAINER | LYS_LIST | LYS_LEAF | LYS_LEAFLIST | LYS_ANYDATA));
}

// A shared leaf requires matching schema nodes all the way up to the root.
// Bound the pair scan for wide forests and repeated top-level lists.
static int cam_disjoint_roots(const struct lyd_node *a, const struct lyd_node *b, const struct ly_ctx *ctx) {
    unsigned int budget = 256;
    a = lyd_first_sibling(a);
    b = lyd_first_sibling(b);
    for (; a; a = a->next) {
        if (!cam_merge_data_root(a, ctx)) return 0;
        for (const struct lyd_node *n = b; n; n = n->next) {
            if (!budget || !cam_merge_data_root(n, ctx) || n->schema == a->schema) return 0;
            --budget;
        }
    }
    return 1;
}
*/
import "C" //nolint:gocritic // cgo pseudo-import

import "runtime"

// DisjointRoots reports whether a bounded scan proved that two data forests
// have no top-level schema node in common. False requires normal conflict checks.
func (t *RawDataTree) DisjointRoots(other *RawDataTree) bool {
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(other)
	if t.requireContext() != nil || other.requireContext() != nil || t.ctx != other.ctx || t.tree == nil || other.tree == nil {
		return false
	}
	defer pinToOSThread()()
	return C.cam_disjoint_roots(t.tree, other.tree, t.ctx) != 0
}
