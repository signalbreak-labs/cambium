// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <libyang/libyang.h>
#include <stdlib.h>
#include <string.h>

struct cam_constraint {
    const char *module, *kind, *expression, *scope;
    char *path, *target;
    const void *origin;
    uint64_t index;
    uint32_t limit;
    ly_bool required;
};

struct cam_constraints {
    struct cam_constraint *rows;
    size_t count, capacity;
};

static void cam_constraints_free(struct cam_constraints *out) {
    for (size_t i = 0; i < out->count; ++i) {
        free(out->rows[i].path);
        free(out->rows[i].target);
    }
    free(out->rows);
}

// Only constrained nodes need path strings. Do not build the whole Go schema
// forest (or cross the Go/C boundary once per node) to find sparse constraints.
static LY_ERR cam_add_constraint(struct cam_constraints *out, const struct lysc_node *node,
        struct cam_constraint row) {
    if (out->count == out->capacity) {
        if (out->capacity > SIZE_MAX / 2 / sizeof row) return LY_EMEM;
        size_t cap = out->capacity ? out->capacity * 2 : 32;
        void *rows = realloc(out->rows, cap * sizeof row);
        if (!rows) return LY_EMEM;
        out->rows = rows;
        out->capacity = cap;
    }
    row.module = node->module->name;
    row.origin = node->priv ? node->priv : (const void *)node;
    row.path = lysc_path(node, LYSC_PATH_LOG, NULL, 0);
    if (!row.path) return LY_EMEM;
    out->rows[out->count++] = row;
    return LY_SUCCESS;
}

static const char *cam_constraint_scope(const struct lysc_node *node, const struct lysc_node *context,
        const struct lyxp_expr *expr, const struct lysc_prefix *prefixes) {
    // A when inherited from uses/augment may be evaluated at an ancestor.
    if (node != context) return "external";
    if (!prefixes) return "unknown";
    uint32_t opts = LYS_FIND_XP_SCHEMA | LYS_FIND_NO_MATCH_ERROR;
    if (node->flags & LYS_IS_OUTPUT) opts |= LYS_FIND_XP_OUTPUT;
    struct ly_set *atoms = NULL;
    if (lys_find_expr_atoms(context, node->module, expr, prefixes, opts, &atoms)) return "unknown";
    const char *scope = "local";
    for (uint32_t i = 0; i < atoms->count; ++i) {
        const struct lysc_node *a = atoms->snodes[i];
        while (a && a != node) a = a->parent;
        if (!a) {
            scope = "external";
            break;
        }
    }
    ly_set_free(atoms, NULL);
    return scope;
}

static LY_ERR cam_references(const struct lysc_node *node, const struct lysc_type *type, struct cam_constraints *out) {
    struct lysc_type **members = NULL;
    if (type->basetype == LY_TYPE_UNION) {
        members = ((const struct lysc_type_union *)type)->types;
    } else if (type->basetype != LY_TYPE_LEAFREF) {
        return LY_SUCCESS;
    }
    struct ly_set *targets = NULL;
    LY_ERR rc = LY_SUCCESS;
    uint32_t next = 0;
    for (uint64_t i = 0; i < (members ? LY_ARRAY_COUNT(members) : 1); ++i) {
        const struct lysc_type *member = members ? members[i] : type;
        if (member->basetype != LY_TYPE_LEAFREF) continue;
        const struct lysc_type_leafref *ref = (const struct lysc_type_leafref *)member;
        if (!targets && (rc = lysc_node_lref_targets(node, &targets))) return rc;
        if (next >= targets->count) {
            rc = LY_ENOTFOUND;
            break;
        }
        struct cam_constraint row = {.kind = "leafref", .index = i, .expression = lyxp_get_expr(ref->path),
            .scope = "external", .required = ref->require_instance};
        row.target = lysc_path(targets->snodes[next++], LYSC_PATH_LOG, NULL, 0);
        if (!row.target) {
            rc = LY_EMEM;
            break;
        }
        rc = cam_add_constraint(out, node, row);
        if (rc) {
            free(row.target);
            break;
        }
    }
    ly_set_free(targets, NULL);
    return rc;
}

static LY_ERR cam_visit_constraints(struct lysc_node *node, void *data, ly_bool *skip) {
    struct cam_constraints *out = data;
    const struct lysc_must *musts = lysc_node_musts(node);
    struct lysc_when **whens = lysc_node_when(node);
    LY_ARRAY_COUNT_TYPE i;
    LY_ERR rc;
    LY_ARRAY_FOR(musts, i) {
        const struct lysc_must *m = &musts[i];
        struct cam_constraint row = {.kind = "must", .index = i, .expression = lyxp_get_expr(m->cond),
            .scope = cam_constraint_scope(node, node, m->cond, m->prefixes)};
        if ((rc = cam_add_constraint(out, node, row))) return rc;
    }
    LY_ARRAY_FOR(whens, i) {
        const struct lysc_when *w = whens[i];
        struct cam_constraint row = {.kind = "when", .index = i, .expression = lyxp_get_expr(w->cond),
            .scope = cam_constraint_scope(node, w->context, w->cond, w->prefixes)};
        if ((rc = cam_add_constraint(out, node, row))) return rc;
    }
    // libyang propagates LYS_MAND_TRUE to containers and lists with a
    // positive minimum. Only these four node kinds can carry mandatory.
    // RFC 7950 section 7.8.2 ignores mandatory on key leaves.
    if ((node->nodetype & (LYS_LEAF | LYS_CHOICE | LYS_ANYDATA | LYS_ANYXML)) &&
            (node->flags & LYS_MAND_TRUE) && !lysc_is_key(node)) {
        if ((rc = cam_add_constraint(out, node, (struct cam_constraint){.kind = "mandatory"}))) return rc;
    }
    const struct lysc_type *type = NULL;
    uint32_t min = 0, max = UINT32_MAX;
    if (node->nodetype == LYS_LIST) {
        const struct lysc_node_list *list = (const struct lysc_node_list *)node;
        min = list->min;
        max = list->max;
    } else if (node->nodetype == LYS_LEAFLIST) {
        const struct lysc_node_leaflist *list = (const struct lysc_node_leaflist *)node;
        min = list->min;
        max = list->max;
        type = list->type;
    } else if (node->nodetype == LYS_LEAF) {
        type = ((const struct lysc_node_leaf *)node)->type;
    }
    if (min && (rc = cam_add_constraint(out, node, (struct cam_constraint){.kind = "min-elements", .limit = min}))) return rc;
    if (max != UINT32_MAX && (rc = cam_add_constraint(out, node, (struct cam_constraint){.kind = "max-elements", .limit = max}))) return rc;
    return type ? cam_references(node, type, out) : LY_SUCCESS;
}

static LY_ERR cam_scan_constraints(const struct ly_ctx *ctx, struct cam_constraints *out) {
    const struct lys_module *mod;
    uint32_t i = 0;
    while ((mod = ly_ctx_get_module_iter(ctx, &i))) {
        if (!mod->implemented) continue;
        LY_ERR rc = lysc_module_dfs_full(mod, cam_visit_constraints, out);
        if (rc) return rc;
    }
    return LY_SUCCESS;
}
*/
import "C" //nolint:gocritic // dupImport pairs the cgo pseudo-import with unsafe

import (
	"fmt"
	"strings"
	"unsafe" //nolint:gocritic // dupImport pairs unsafe with the cgo pseudo-import
)

// RawConstraint is one occurrence in a compiled schema. First groups repeated
// instantiations of the same parsed node, slot and restriction within this scan.
type RawConstraint struct {
	Module, Path, Kind, Expression, Target, Scope string
	Limit                                         uint32
	Required, First                               bool
}

// Constraints copies all paths and expressions while holding the schema stable.
func (c *RawContext) Constraints(modules []string) ([]RawConstraint, error) {
	defer pinToOSThread()()
	err := c.acquire()
	if err != nil {
		return nil, err
	}
	defer c.release()
	defer c.holdSchema()()
	defer collectErrors(c.ctx)()
	filter := make(map[string]bool, len(modules))
	for _, name := range modules {
		if name == "" || strings.IndexByte(name, 0) >= 0 {
			return nil, fmt.Errorf("invalid constraint module %q", name)
		}
		s := C.CString(name)
		mod := C.ly_ctx_get_module_implemented(c.ctx, s)
		C.free(unsafe.Pointer(s))
		if mod == nil {
			return nil, fmt.Errorf("constraint module %q is not implemented", name)
		}
		filter[name] = true
	}
	var out C.struct_cam_constraints
	defer C.cam_constraints_free(&out)                                 //nolint:gocritic // dupSubExpr on cgo-generated pointer checks
	if rc := C.cam_scan_constraints(c.ctx, &out); rc != C.LY_SUCCESS { //nolint:gocritic // dupSubExpr on cgo-generated pointer checks
		return nil, fmt.Errorf("scan compiled constraints: libyang error %d", rc)
	}
	type restriction struct {
		origin     unsafe.Pointer
		index      C.uint64_t
		kind, expr string
		limit      uint32
		required   bool
	}
	seen := make(map[restriction]bool)
	var rows []RawConstraint
	for _, r := range unsafe.Slice(out.rows, out.count) {
		mod := C.GoString(r.module)
		if len(filter) > 0 && !filter[mod] {
			continue
		}
		key := restriction{r.origin, r.index, C.GoString(r.kind), C.GoString(r.expression), uint32(r.limit), r.required != 0}
		rows = append(rows, RawConstraint{
			Module: mod, Path: C.GoString(r.path), Kind: key.kind, Expression: key.expr,
			Target: C.GoString(r.target), Scope: C.GoString(r.scope),
			Limit: key.limit, Required: key.required, First: !seen[key],
		})
		seen[key] = true
	}
	return rows, nil
}
