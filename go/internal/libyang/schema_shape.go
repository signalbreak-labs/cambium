// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyang

/*
#include <libyang/libyang.h>
#include <stdlib.h>
#include <string.h>

struct cam_shape_row {
    const struct lysc_node *node;
    size_t depth;
    uint32_t base, min, max;
};

struct cam_shape {
    struct cam_shape_row *rows;
    size_t count;
};

// Match actual schema edges, including choice and case. A data-path lookup
// would skip both. The Go caller checks the grammar before making this copy.
static const struct lysc_node *cam_shape_root(const struct ly_ctx *ctx, char *step) {
    const struct lysc_node *parent = NULL;
    const struct lys_module *module = NULL;
    while (step) {
        char *next = strchr(step, '/');
        if (next) *next++ = '\0';
        char *name = strchr(step, ':');
        if (name) {
            *name++ = '\0';
            module = ly_ctx_get_module_implemented(ctx, step);
        } else {
            name = step;
        }
        if (!module || !module->compiled) return NULL;
        const struct lysc_node *n = parent ? lysc_node_child(parent) : module->compiled->data;
        while (n && n->parent == parent && (n->module != module || strcmp(n->name, name))) {
            n = n->next;
        }
        if (!n || n->parent != parent) return NULL;
        parent = n;
        step = next;
    }
    return parent;
}

// A single iterative walk avoids a cgo call per node, recursion on deep
// schemas and copies of unselected siblings. Case siblings may share a chain.
static LY_ERR cam_schema_shape(const struct ly_ctx *ctx, char *path, size_t limit, struct cam_shape *out) {
    const struct lysc_node *root = cam_shape_root(ctx, path);
    if (!root) return LY_ENOTFOUND;
    size_t depth = 0, capacity = 0;
    const struct lysc_node *n = root;
    for (;;) {
        if (out->count == limit) return LY_EINCOMPLETE;
        if (out->count == capacity) {
            if (capacity > SIZE_MAX / 2 / sizeof *out->rows) return LY_EMEM;
            capacity = capacity ? capacity * 2 : 32;
            if (capacity > limit) capacity = limit;
            void *rows = realloc(out->rows, capacity * sizeof *out->rows);
            if (!rows) return LY_EMEM;
            out->rows = rows;
        }
        struct cam_shape_row row = {.node = n, .depth = depth};
        if (n->nodetype == LYS_LEAF) {
            row.base = ((const struct lysc_node_leaf *)n)->type->basetype;
        } else if (n->nodetype == LYS_LEAFLIST) {
            const struct lysc_node_leaflist *ll = (const struct lysc_node_leaflist *)n;
            row.base = ll->type->basetype;
            row.min = ll->min;
            row.max = ll->max;
        } else if (n->nodetype == LYS_LIST) {
            const struct lysc_node_list *list = (const struct lysc_node_list *)n;
            row.min = list->min;
            row.max = list->max;
        }
        out->rows[out->count++] = row;

        const struct lysc_node *child = lysc_node_child(n);
        if (child && child->parent == n) {
            n = child;
            ++depth;
            continue;
        }
        while (n != root && (!n->next || n->next->parent != n->parent)) {
            n = n->parent;
            --depth;
        }
        if (n == root) return LY_SUCCESS;
        n = n->next;
    }
}
*/
import "C" //nolint:gocritic // cgo pseudo-import

import (
	"errors"
	"fmt"
	"regexp"
	"unsafe" //nolint:gocritic // pairs unsafe with the cgo pseudo-import
)

// RawSchemaField contains no pointers into the native context.
type RawSchemaField struct {
	Name, Module, Namespace, Revision, Description, Kind string
	Depth                                                int
	BaseType                                             RawBaseType
	Config                                               RawConfig
	Status                                               RawStatus
	OrderedByUser, IsKey, Mandatory, Presence            bool
	MinElements, MaxElements                             uint32
}

// ErrSchemaShapeLimit indicates that the requested node budget was exceeded.
var ErrSchemaShapeLimit = errors.New("schema shape node limit exceeded")

var shapePath = regexp.MustCompile(`^/` + pathID + `:` + pathID + `(?:/` + pathName + `)*$`)

// SchemaShape takes a structural snapshot while the compiled schema is stable.
func (c *RawContext) SchemaShape(path string, maxNodes int) ([]RawSchemaField, error) {
	if maxNodes < 1 {
		return nil, fmt.Errorf("%w: maxNodes must be positive", ErrSchemaShapeLimit)
	}
	if !shapePath.MatchString(path) {
		return nil, fmt.Errorf("invalid absolute schema path %q", path)
	}
	defer pinToOSThread()()
	err := c.acquire()
	if err != nil {
		return nil, err
	}
	defer c.release()
	defer c.holdSchema()()
	p := C.CString(path[1:])
	defer C.free(unsafe.Pointer(p))
	var out C.struct_cam_shape
	rc := C.cam_schema_shape(c.ctx, p, C.size_t(maxNodes), &out) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	defer C.free(unsafe.Pointer(out.rows))
	switch rc {
	case C.LY_EINCOMPLETE:
		return nil, fmt.Errorf("%w: %d nodes at %q", ErrSchemaShapeLimit, maxNodes, path)
	case C.LY_ENOTFOUND:
		return nil, fmt.Errorf("schema path not found: %q", path)
	case C.LY_SUCCESS:
	default:
		return nil, fmt.Errorf("read schema shape: libyang error %d", rc)
	}
	fields := make([]RawSchemaField, int(out.count))
	for i, row := range unsafe.Slice(out.rows, out.count) {
		n := row.node
		flags := uint32(n.flags)
		nt := uint16(n.nodetype)
		field := RawSchemaField{
			Name: cstrValue(n.name), Module: cstrValue(n.module.name), Namespace: cstrValue(n.module.ns),
			Revision: cstrValue(n.module.revision), Description: cstrValue(n.dsc), Kind: schemaKindName(nt),
			Depth: int(row.depth), BaseType: baseTypeFromRaw(uint32(row.base)),
			Config: schemaConfig(flags), Status: schemaStatus(flags),
			OrderedByUser: isUserOrderedSchema(nt, flags),
			IsKey:         nt == lysLeaf && flags&lysKey != 0, Mandatory: flags&lysMandTrue != 0,
			Presence: nt == lysContainer && flags&lysPresence != 0, MinElements: uint32(row.min),
		}
		if upper := uint32(row.max); upper != ^uint32(0) {
			field.MaxElements = upper
		}
		fields[i] = field
	}
	return fields, nil
}
