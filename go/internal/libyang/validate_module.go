// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <stdlib.h>
#include <string.h>
#include <libyang/libyang.h>

enum cam_scope_status { CAM_SCOPE_OK, CAM_SCOPE_INVALID, CAM_SCOPE_WHEN };

static enum cam_scope_status cam_ordinary_data(const struct lyd_node *root, const struct lys_module *mod, int foreign) {
    // An action or notification may be nested under an ordinary container.
    const struct lyd_node *n;
    LYD_TREE_DFS_BEGIN(root, n) {
        if (!n->schema || !n->schema->module || n->schema->module->ctx != mod->ctx ||
                (n->flags & LYD_EXT) ||
                !(n->schema->nodetype & (LYS_CONTAINER | LYS_LIST | LYS_LEAF | LYS_LEAFLIST | LYS_ANYDATA))) {
            return CAM_SCOPE_INVALID;
        }
        // libyang can leave target conditions unresolved if they read an
        // unevaluated foreign when. The scoped call never processes that peer.
        if (foreign && !(n->flags & LYD_WHEN_TRUE) && lysc_has_when(n->schema)) {
            return CAM_SCOPE_WHEN;
        }
        LYD_TREE_DFS_END(root, n);
    }
    return CAM_SCOPE_OK;
}

static int cam_module_has_roots(const struct lys_module *mod) {
    const struct lysc_node *root = lys_getnext(NULL, NULL, mod->compiled, 0);
    return root && (root->nodetype & (LYS_CONTAINER | LYS_LIST | LYS_LEAF | LYS_LEAFLIST | LYS_ANYDATA));
}

// lyd_first_module_sibling searches by owner name and validation stops at
// the next owner. Check the native ordering before relying on either property.
static enum cam_scope_status cam_module_forest(const struct lyd_node *first, const struct lys_module *mod) {
    const struct lys_module *prev = NULL;
    for (const struct lyd_node *n = first; n; n = n->next) {
        if (n->parent || !n->schema || lysc_data_parent(n->schema)) return CAM_SCOPE_INVALID;
        const struct lys_module *owner = lyd_owner_module(n);
        if (!owner || (prev && strcmp(prev->name, owner->name) > 0)) return CAM_SCOPE_INVALID;
        enum cam_scope_status status = cam_ordinary_data(n, mod, owner != mod);
        if (status != CAM_SCOPE_OK) return status;
        prev = owner;
    }
    return CAM_SCOPE_OK;
}
*/
import "C" //nolint:gocritic // cgo pseudo-import

import (
	"fmt"
	"runtime"
	"unsafe" //nolint:gocritic // dupImport pairs unsafe with the cgo pseudo-import
)

// ValidateModuleCollect validates the roots owned by an implemented module.
// Sibling data is visible to constraints but is not independently validated.
func (t *RawDataTree) ValidateModuleCollect(name string, options uint32) ([]RawDiagnostic, error) {
	err := t.requireContext()
	if err != nil {
		return nil, err
	}
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	if options&ValidatePresent != 0 {
		return nil, fmt.Errorf("module validation does not support Present")
	}
	if name == "" {
		return nil, fmt.Errorf("module name is required")
	}
	err = checkNul([]byte(name))
	if err != nil {
		return nil, err
	}

	defer pinToOSThread()()
	defer collectErrors(t.ctx)()
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	mod := C.ly_ctx_get_module_implemented(t.ctx, cname)
	if mod == nil || mod.compiled == nil {
		return nil, fmt.Errorf("module %q is not implemented", name)
	}
	if C.cam_module_has_roots(mod) == 0 {
		return nil, fmt.Errorf("module %q has no top-level data, select the module owning the data roots", name)
	}
	if t.tree != nil {
		first := C.lyd_first_sibling(t.tree)
		switch C.cam_module_forest(first, mod) {
		case C.CAM_SCOPE_WHEN:
			return nil, fmt.Errorf("module validation requires evaluated when conditions in other modules")
		case C.CAM_SCOPE_OK:
		default:
			return nil, fmt.Errorf("module validation requires ordinary top-level data in module order")
		}
		t.tree = first
	}
	rc := C.lyd_validate_module(&t.tree, mod, C.uint32_t(options), nil) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	return t.validationResult(rc, true)
}
