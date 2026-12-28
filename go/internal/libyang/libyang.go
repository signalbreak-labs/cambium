// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

// Package libyang is Cambium's internal cgo FFI over a vendored, statically
// linked libyang + PCRE2 (built by build.sh into .build/). It is the ONLY place
// in the Go tree that touches C; the public github.com/.../go/cambium package
// imports zero cgo so the hexagonal core stays free of libyang types.
//
// Calls are coarse-grained by mandate: a whole document is parsed / serialized /
// validated per cgo call. There is no per-node cgo and no C->Go callback in any
// hot path, per the language-neutral adapter contract (see /spec,
// /conformance, and docs/contributing/adding-a-binding.md).
//
//go:build cgo

package libyang

/*
#cgo CFLAGS: -I${SRCDIR}/.build/libyang-install/include -I${SRCDIR}/.build/pcre2-install/include
#cgo LDFLAGS: ${SRCDIR}/.build/libyang-install/lib/libyang.a ${SRCDIR}/.build/pcre2-install/lib/libpcre2-8.a -lm -lpthread
#cgo linux LDFLAGS: -ldl

#include <stdlib.h>
#include <libyang/libyang.h>
#include <libyang/metadata.h>

// libyang retains this pointer until the pinned thread restores its prior
// options. The shared value is read-only and must live in C memory.
static uint32_t cam_log_options = LY_LOLOG | LY_LOSTORE;

static uint32_t *cam_collect_errors(void) {
    return ly_temp_log_options(&cam_log_options);
}

// A stale archive can lose the override inside the xpath1.0 plugin.
static int cam_collection_intact(void) {
    return cam_collect_errors() == &cam_log_options;
}

// lyd_parent is a function-like macro in libyang, so it cannot be called from
// cgo directly. Wrap it (and normalize the return to a generic node pointer).
static struct lyd_node *cam_lyd_parent(struct lyd_node *node) {
	return node ? (struct lyd_node *)node->parent : NULL;
}

// An opaque node has a name, but no schema node.
static const char *cam_lyd_name(const struct lyd_node *node) {
	return LYD_NAME(node);
}

// lyd_child and lyd_get_value are static inline in tree_data.h; wrap them so
// Go calls a stable C function and so node-type gating lives in one place.
static struct lyd_node *cam_lyd_child(const struct lyd_node *node) {
	return lyd_child(node);
}

static ly_bool cam_is_leaf(const struct lyd_node *node) {
    if (node->schema) return node->schema->nodetype == LYS_LEAF;
    const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)node;
    if (opaq->child) return 0;
    uint32_t hints = opaq->hints & 0xFFFFu;
    return hints == LYD_HINT_DATA ||
        !(hints & (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER));
}

ly_bool cam_tree_in_anyxml(const struct lyd_node *node);
ly_bool cam_is_empty_json_array_opaq(const struct lyd_node *node);
ly_bool cam_node_has_printable_meta(const struct lyd_node *node);
const struct lyd_node *cam_find_opaq_meta_sibling(const struct lyd_node *first_sib, const struct lyd_node *node);
LY_ERR cam_promote_anyxml_meta(struct lyd_node *target);
const struct lysc_node *cam_anyxml_opaq_snode(const struct lyd_node *opaq);
const struct lysc_node *cam_opaque_schema(const struct lyd_node *parent_trg, const struct lyd_node *src);
ly_bool cam_opaq_matches_schema(const struct lyd_node *opaq, const struct lysc_node *schema);
LY_ERR cam_check_unlink_tree(const struct lyd_node *node);
LY_ERR cam_check_insert_into_anyxml(const struct lyd_node *node);
void cam_canonicalize_into_anyxml(struct lyd_node *node);
void cam_mark_target_meta_opaq(struct lyd_node *first);
LY_ERR cam_promote_tree_meta(struct lyd_node *first);

static ly_bool cam_anyxml_has_dup_inst(const struct lyd_node *first_sib, const struct lyd_node *candidate) {
    if (!candidate || !candidate->schema || lysc_is_dup_inst_list(candidate->schema)) return 0;
    if ((candidate->flags & LYD_DEFAULT) && !cam_node_has_printable_meta(candidate)) return 0;
    for (const struct lyd_node *sib = lyd_first_sibling(first_sib); sib; sib = sib->next) {
        if (sib == candidate || sib->schema != candidate->schema) continue;
        if ((sib->flags & LYD_DEFAULT) && !cam_node_has_printable_meta(sib)) continue;
        if (!lyd_compare_single(sib, candidate, 0)) return 1;
    }
    return 0;
}

static const struct lysc_node *cam_leaf_schema(const struct lyd_node *node) {
    if (!node) return NULL;
    if (node->schema) return (node->schema->nodetype == LYS_LEAF) ? node->schema : NULL;
    const struct lysc_node *s = cam_anyxml_opaq_snode(node);
    if (!s) s = cam_opaque_schema(lyd_parent(node), node);
    return (s && s->nodetype == LYS_LEAF) ? s : NULL;
}

static ly_bool cam_same_name(const struct lyd_node *node, const struct lyd_node *other) {
    if (!node->schema && other->schema) return cam_opaq_matches_schema(node, other->schema);
    if (node->schema && !other->schema) return cam_opaq_matches_schema(other, node->schema);
    if (!node->schema && !other->schema && cam_tree_in_anyxml(lyd_parent(node))) {
        const struct lysc_node *s1 = cam_anyxml_opaq_snode(node);
        const struct lysc_node *s2 = cam_anyxml_opaq_snode(other);
        if (s1 || s2) return s1 == s2;
        return !strcmp(LYD_NAME(node), LYD_NAME(other));
    }
    if (!node->schema && !other->schema) {
        const struct lyd_node_opaq *o1 = (const struct lyd_node_opaq *)node;
        const struct lyd_node_opaq *o2 = (const struct lyd_node_opaq *)other;
        if (!o1->name.module_name && o2->name.module_name) {
            const struct lysc_node *s = cam_opaque_schema(lyd_parent(other), other);
            if (s) return cam_opaq_matches_schema(node, s);
        } else if (o1->name.module_name && !o2->name.module_name) {
            const struct lysc_node *s = cam_opaque_schema(lyd_parent(node), node);
            if (s) return cam_opaq_matches_schema(other, s);
        }
    }
    return lyd_node_module(node) == lyd_node_module(other) && !strcmp(LYD_NAME(node), LYD_NAME(other));
}

// The next node that a node from NewPath replaces: a default, the opaque node
// of a leaf, or an empty JSON array placeholder for a list/leaf-list inside anyxml.
static struct lyd_node *cam_replaced(const struct lyd_node *added) {
    if (!added) return NULL;
    ly_bool leaf = cam_is_leaf(added);
    ly_bool schema_leaf = cam_leaf_schema(added) != NULL;
    const struct lysc_node *any_arr_snode = NULL;
    const struct lysc_node *s = added->schema ? added->schema : cam_anyxml_opaq_snode(added);
    if (!s && !added->schema) s = cam_opaque_schema(lyd_parent(added), added);
    if (s && (s->nodetype & (LYS_LIST | LYS_LEAFLIST))) {
        any_arr_snode = s;
    }
    if (!leaf && !any_arr_snode && added->schema && (added->schema->nodetype != LYS_LEAFLIST ||
        !((const struct lysc_node_leaflist *)added->schema)->dflts)) return NULL;
    for (struct lyd_node *node = lyd_first_sibling(added); node; node = node->next) {
        if (node == added) continue;
        if (any_arr_snode && !node->schema && cam_is_empty_json_array_opaq(node) &&
            cam_opaq_matches_schema(node, any_arr_snode)) return node;
        if ((node->schema ? node->flags & LYD_DEFAULT : (leaf && (schema_leaf || cam_is_leaf(node)))) &&
            cam_same_name(node, added)) return node;
    }
    return NULL;
}

// Give the annotations of an opaque leaf to the node that replaces it. A valid
// node can have only valid ones.
static LY_ERR cam_keep_annotations(struct lyd_node *added) {
    if (!added || !cam_is_leaf(added)) return LY_SUCCESS;
    ly_bool schema_leaf = cam_leaf_schema(added) != NULL;
    struct lyd_node *node = lyd_first_sibling(added);
    while (node && (node == added || node->schema || (!schema_leaf && !cam_is_leaf(node)) || !cam_same_name(node, added))) node = node->next;
    if (!node) return LY_SUCCESS;
    struct lyd_node_opaq *old = (struct lyd_node_opaq *)node;
    if (!added->schema) {
        ((struct lyd_node_opaq *)added)->attr = old->attr;
        for (struct lyd_attr *attr = old->attr; attr; attr = attr->next) attr->parent = (struct lyd_node_opaq *)added;
        old->attr = NULL;
    }
    for (struct lyd_attr *attr = old->attr; attr; attr = attr->next) {
        LY_ERR rc = lyd_new_meta2(LYD_CTX(added), added, 0, attr, NULL);
        if (rc) return rc;
    }
    return LY_SUCCESS;
}

// Of the engine: mark a node as new in its tree, check defaults, and drop false conditional defaults.
void cam_mark_new(struct lyd_node *node);
void cam_mark_imported_default(struct lyd_node *node);
ly_bool cam_stays(const struct lyd_node *node, ly_bool keep_state);
ly_bool cam_default_unused(const struct lyd_node *siblings, const struct lyd_node *parent, const struct lysc_node *schema);
LY_ERR cam_drop_false_defaults(struct lyd_node **tree);

// Mark the nodes that come from another tree. Validation has not accepted them in
// the tree that they are in now, or not without the rest of the data.
static void cam_mark_tree(struct lyd_node *tree, ly_bool mark_defaults) {
    struct lyd_node *node;
    LYD_TREE_DFS_BEGIN(tree, node) {
        if (mark_defaults && node->schema && (node->flags & LYD_DEFAULT) && !cam_stays(node, 0)) {
            cam_mark_imported_default(node);
        } else {
            cam_mark_new(node);
        }
        LYD_TREE_DFS_END(tree, node);
    }
}

// Validation compares only new entries with the others. An entry with another key
// is new data for both duplicate and descendant when checks.
static void cam_check_entry(struct lyd_node *node) {
    if (lysc_is_key(node->schema)) {
        node = lyd_parent(node);
        if (node) cam_mark_tree(node, 0);
    } else if (node) {
        cam_mark_new(node);
    }
}

static ly_bool cam_any_metadata(const struct lyd_node *tree) {
    const struct lyd_node *node;
    LYD_TREE_DFS_BEGIN(tree, node) {
        if (node->schema) {
            for (const struct lyd_meta *m = node->meta; m; m = m->next) {
                if (!lyd_meta_is_internal(m)) return 1;
            }
        }
        LYD_TREE_DFS_END(tree, node);
    }
    return 0;
}

static const char *cam_lyd_get_value(const struct lyd_node *node) {
	return lyd_get_value(node);
}

static const char *cam_lyd_get_meta_value(const struct lyd_meta *meta) {
	return lyd_get_meta_value(meta);
}

// The type of a value of a union is that of the member which accepted it.
static const struct lysc_type *cam_value_type(const struct lyd_node *node) {
	const struct lyd_value *value = &((const struct lyd_node_term *)node)->value;
	while (value->realtype->basetype == LY_TYPE_UNION) {
		value = &value->subvalue->value;
	}
	return value->realtype;
}

ly_bool cam_keeps_type(const struct lysc_type *type, struct lyd_value *value);

static ly_bool cam_same_settled_leaf(const struct lyd_node *trg, const struct lyd_node *src) {
	const struct lysc_type *ltype = ((const struct lysc_node_leaf *)src->schema)->type;
	if (cam_value_type(trg) == cam_value_type(src)) return 1;
	if ((trg->flags & LYD_NEW) && !cam_keeps_type(ltype, &((struct lyd_node_term *)trg)->value)) return 1;
	if ((src->flags & LYD_NEW) && !cam_keeps_type(ltype, &((struct lyd_node_term *)src)->value)) return 1;
	return 0;
}

static ly_bool cam_same_list_keys(const struct lyd_node *trg, const struct lyd_node *src) {
	const struct lyd_node *k1 = lyd_child(trg), *k2 = lyd_child(src);
	while (k1 && k2 && k1->schema && lysc_is_key(k1->schema)) {
		if (strcmp(lyd_get_value(k1), lyd_get_value(k2)) || !cam_same_settled_leaf(k1, k2)) return 0;
		k1 = k1->next;
		k2 = k2->next;
	}
	return 1;
}

static const struct lyd_node *cam_merge_type_conflict(const struct lyd_node *trg_first, const struct lyd_node *src_first) {
	if (!trg_first || !src_first) return NULL;
	for (const struct lyd_node *src = lyd_first_sibling(src_first); src; src = src->next) {
		if (!src->schema || (src->flags & LYD_DEFAULT)) continue;
		struct lyd_node *trg = NULL;
		if (src->schema->nodetype == LYS_LIST) {
			if (src->schema->flags & LYS_KEYLESS) continue;
			for (lyd_find_sibling_val(trg_first, src->schema, NULL, 0, &trg);
				trg && trg->schema == src->schema; trg = trg->next) {
				if (cam_same_list_keys(trg, src)) break;
			}
			if (!trg || trg->schema != src->schema) continue;
			const struct lyd_node *c = cam_merge_type_conflict(lyd_child(trg), lyd_child(src));
			if (c) return c;
		} else if (src->schema->nodetype == LYS_LEAF) {
			if (lysc_is_key(src->schema)) continue;
			if (lyd_find_sibling_val(trg_first, src->schema, NULL, 0, &trg) || !trg) continue;
			if (trg->flags & LYD_DEFAULT) continue;
			if (!cam_same_settled_leaf(trg, src)) return trg;
		} else if (src->schema->nodetype & LYD_NODE_INNER) {
			if (lyd_find_sibling_val(trg_first, src->schema, NULL, 0, &trg) || !trg) continue;
			const struct lyd_node *c = cam_merge_type_conflict(lyd_child(trg), lyd_child(src));
			if (c) return c;
		}
	}
	return NULL;
}

// Canonical metadata name constants. Returned by stable C helpers so the
// NUL-terminated strings have process lifetime and are safe to pass into
// libyang metadata lookups.
static const char *cam_cstr_yang(void) { return "yang"; }
static const char *cam_cstr_operation(void) { return "operation"; }
static const char *cam_cstr_orig_value(void) { return "orig-value"; }

// The ly_set dnodes member is a union; cgo sees it as opaque, so access it
// through a tiny helper. The set does not own the pointed-to nodes.
static struct lyd_node *cam_set_dnode(const struct ly_set *set, uint32_t i) {
	return set->dnodes[i];
}
*/
import "C" //nolint:gocritic // dupImport false positive: gocritic pairs the cgo "C" pseudo-import with "unsafe"

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe" //nolint:gocritic // dupImport false positive: gocritic pairs "unsafe" with the cgo "C" pseudo-import
)

// ErrContextClosed is returned by RawContext operations invoked after Close.
var ErrContextClosed = errors.New("libyang: context closed")

// ErrContextFrozen is returned by module loads after the context creates its
// first data tree or completes a batch with corrected sources.
var ErrContextFrozen = errors.New("libyang: context frozen: modules cannot be loaded")

// pinToOSThread pins the calling goroutine to its OS thread for one libyang
// operation plus its error retrieval. libyang stores ly_err_item lists per
// (context, OS thread) (ly_common.h "thread-specific errors"), so the
// operation and the subsequent ly_err_first/ly_err_clean must execute on
// the same OS thread or diagnostics are read from the wrong list.
func pinToOSThread() func() {
	runtime.LockOSThread()
	return runtime.UnlockOSThread
}

// Parse / print / validate option bits, re-exported so the safe core can map
// its typed flags without importing C.
var (
	// Parse options.
	ParseOnly               = uint32(C.LYD_PARSE_ONLY)
	ParseStrict             = uint32(C.LYD_PARSE_STRICT)
	ParseOpaque             = uint32(C.LYD_PARSE_OPAQ)
	ParseNoState            = uint32(C.LYD_PARSE_NO_STATE)
	ParseLybSkipModuleCheck = uint32(C.LYD_PARSE_LYB_SKIP_MODULE_CHECK)

	// Print options.
	PrintWithSiblings = uint32(C.LYD_PRINT_SIBLINGS)
	PrintShrink       = uint32(C.LYD_PRINT_SHRINK)
	PrintEmptyCont    = uint32(C.LYD_PRINT_EMPTY_CONT)
	PrintWDExplicit   = uint32(C.LYD_PRINT_WD_EXPLICIT)
	PrintWDTrim       = uint32(C.LYD_PRINT_WD_TRIM)
	PrintWDAll        = uint32(C.LYD_PRINT_WD_ALL)
	PrintWDAllTag     = uint32(C.LYD_PRINT_WD_ALL_TAG)

	// Validate options.
	ValidateNoState    = uint32(C.LYD_VALIDATE_NO_STATE)
	ValidatePresent    = uint32(C.LYD_VALIDATE_PRESENT)
	ValidateMultiError = uint32(C.LYD_VALIDATE_MULTI_ERROR)

	// new_path options.
	NewPathUpdate = uint32(C.LYD_NEW_PATH_UPDATE)
	NewPathOutput = uint32(C.LYD_NEW_VAL_OUTPUT)
	NewPathOpaque = uint32(C.LYD_NEW_PATH_OPAQ)

	// add_defaults options.
	ImplicitNoState = uint32(C.LYD_IMPLICIT_NO_STATE)
	ImplicitOutput  = uint32(C.LYD_IMPLICIT_OUTPUT)
)

// Format is a libyang wire format.
type Format int

const (
	// FormatXML is RFC 7950 XML.
	FormatXML Format = iota
	// FormatJSON is RFC 7951 JSON.
	FormatJSON
	// FormatJSONIETF is RFC 7951 JSON as used by gNMI JSON_IETF.
	FormatJSONIETF
	// FormatLYB is libyang's binary LYB format.
	FormatLYB
)

func (f Format) c() C.LYD_FORMAT {
	switch f {
	case FormatJSON, FormatJSONIETF:
		return C.LYD_JSON
	case FormatLYB:
		return C.LYD_LYB
	default:
		return C.LYD_XML
	}
}

// ParseOptions is a bitset of LYD_PARSE_* flags.
type ParseOptions uint32

// OpType selects the kind of operation document for ParseOp.
type OpType int

const (
	// OpRPC is a YANG RPC.
	OpRPC OpType = iota
	// OpNotification is a YANG notification.
	OpNotification
	// OpReply is a YANG RPC/action reply.
	OpReply
)

func (t OpType) c() C.enum_lyd_type {
	switch t {
	case OpNotification:
		return C.LYD_TYPE_NOTIF_YANG
	case OpReply:
		return C.LYD_TYPE_REPLY_YANG
	default:
		return C.LYD_TYPE_RPC_YANG
	}
}

// RawContext owns a libyang ly_ctx. Build-once-then-frozen: set search paths and
// load modules during setup, then parse. Free with Close (a finalizer is a
// backstop).
//
// The freeze is enforced. Loading a module can make libyang recompile the whole
// schema (an augment or deviation of an existing module), which frees the
// compiled nodes every existing data tree points at. So the first data tree
// created from the context freezes it for good: LoadModule and
// LoadModuleFromPath then fail with ErrContextFrozen before reaching libyang.
// Until then, tree-creating calls hold loadMu shared, so a load racing the
// first parse either finishes first or observes the freeze.
//
// A data tree references the context's schema and dictionary, so the context
// must outlive every tree/diff created from it. To make that safe even when a
// caller Closes the context before its trees are collected, the context holds a
// live-tree refcount: ly_ctx_destroy is deferred until the last tree/diff is
// freed (retain/release). Without this, a tree finalizer running after an
// explicit Close would lyd_free_all over freed schema/dictionary memory.
type RawContext struct {
	ctx       *C.struct_ly_ctx
	live      int64 // outstanding RawDataTree/RawDataDiff that free ctx-owned data
	closeReq  int32 // Close() requested
	destroyed int32 // ly_ctx_destroy performed (exactly-once)
	frozen    int32 // module loads are refused (atomic)
	// loadMu is held exclusively by module loads and shared by tree-creating
	// calls until the context is frozen; afterwards those read only frozen.
	loadMu sync.RWMutex
}

// NewContext creates an empty context with no search path.
func NewContext() (*RawContext, error) {
	return newContext(0)
}

func newContext(options C.uint32_t) (*RawContext, error) {
	defer pinToOSThread()()
	var ctx *C.struct_ly_ctx
	options |= C.LY_CTX_NO_YANGLIBRARY | C.LY_CTX_LEAFREF_EXTENDED | C.LY_CTX_SET_PRIV_PARSED
	rc := C.ly_ctx_new(nil, options, &ctx) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, fmt.Errorf("ly_ctx_new failed: rc=%d", int(rc))
	}
	if ctx == nil {
		return nil, fmt.Errorf("ly_ctx_new returned null")
	}
	c := &RawContext{ctx: ctx}
	runtime.SetFinalizer(c, (*RawContext).finalize)
	return c, nil
}

// LoadModules builds a private context so that a failed batch can be discarded
// without exposing parsed but uncompiled modules to any caller.
func LoadModules(searchPaths, names []string, implementReferences bool) (*RawContext, error) {
	return LoadModulesWithSources(searchPaths, names, implementReferences, nil)
}

// LoadModulesWithSources resolves targeted modules from the given YANG text.
// Every source must be consumed by this batch. A successful corrected context
// is frozen to prevent later module loads from bypassing that snapshot.
func LoadModulesWithSources(searchPaths, names []string, implementReferences bool, sources []ModuleSource) (*RawContext, error) {
	// Keep the engine's operation-local diagnostics on one thread from the
	// first deferred module load through compilation or cleanup.
	defer pinToOSThread()()
	options := C.uint32_t(C.LY_CTX_EXPLICIT_COMPILE)
	if implementReferences {
		options |= C.LY_CTX_REF_IMPLEMENTED
	}
	c, err := newContext(options)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		err = c.loadAndCompile(searchPaths, names)
	} else {
		err = c.loadWithSources(searchPaths, names, sources)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *RawContext) loadAndCompile(searchPaths, names []string) error {
	for _, path := range searchPaths {
		err := checkNul([]byte(path))
		if err != nil {
			return fmt.Errorf("set search path %q: %w", path, err)
		}
		err = c.SetSearchPath(path)
		if err != nil {
			return err
		}
	}
	for _, name := range names {
		err := checkNul([]byte(name))
		if err != nil {
			return fmt.Errorf("load module %q: %w", name, err)
		}
		err = c.LoadModule(name)
		if err != nil {
			return err
		}
	}

	if rc := C.ly_ctx_compile(c.ctx); rc != C.LY_SUCCESS {
		op := "compile modules"
		if item := C.ly_err_first(c.ctx); item != nil && item.schema_path != nil {
			op += " at " + C.GoString(item.schema_path)
		}
		return lyError(c.ctx, op, int(rc))
	}
	// A later LoadModule on the published context must again compile eagerly.
	if rc := C.ly_ctx_unset_options(c.ctx, C.LY_CTX_EXPLICIT_COMPILE); rc != C.LY_SUCCESS {
		return lyError(c.ctx, "restore automatic compilation", int(rc))
	}
	return nil
}

// SetSearchPath appends a directory to the module search path.
func (c *RawContext) SetSearchPath(path string) error {
	defer pinToOSThread()()
	if err := c.acquire(); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return err
	}
	defer c.release()
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	rc := C.ly_ctx_set_searchdir(c.ctx, cpath)
	if rc != C.LY_SUCCESS {
		return lyError(c.ctx, fmt.Sprintf("set search path %q", path), int(rc))
	}
	return nil
}

// LoadModule implements a YANG module with its current feature settings. It fails
// with ErrContextFrozen once the context has created a data tree.
func (c *RawContext) LoadModule(name string) error {
	defer pinToOSThread()()
	if err := c.acquire(); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return err
	}
	defer c.release()
	unlock, err := c.beginLoad()
	if err != nil {
		return err
	}
	defer unlock()
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	mod := C.ly_ctx_load_module(c.ctx, cname, nil, nil)
	if mod == nil {
		return lyError(c.ctx, fmt.Sprintf("load module %q", name), 0)
	}
	return nil
}

// checkNul rejects interior NUL bytes to match Rust CString::new parity.
func checkNul(data []byte) error {
	for i, b := range data {
		if b == 0 {
			return fmt.Errorf("input contains interior NUL byte at offset %d", i)
		}
	}
	return nil
}

// ParseData parses a whole data document in a single cgo call.
func (c *RawContext) ParseData(format Format, parseOptions uint32, data []byte) (*RawDataTree, error) {
	tree, _, err := c.parseData(format, parseOptions, 0, data, false)
	return tree, err
}

// ParseDataCollect runs parsing and validation together. Exactly one of a
// complete tree, engine diagnostics or an operational error is returned.
func (c *RawContext) ParseDataCollect(format Format, parseOptions, validateOptions uint32, data []byte) (*RawDataTree, []RawDiagnostic, error) {
	return c.parseData(format, parseOptions, validateOptions, data, true)
}

func (c *RawContext) parseData(format Format, parseOptions, validateOptions uint32, data []byte, collect bool) (*RawDataTree, []RawDiagnostic, error) {
	defer pinToOSThread()()
	if err := c.acquire(); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return nil, nil, err
	}
	defer c.release()
	defer c.holdSchema()()
	var keepAlive []byte
	var cdata *C.char
	if format == FormatLYB {
		keepAlive = append(append([]byte(nil), data...), 0)
		cdata = (*C.char)(unsafe.Pointer(&keepAlive[0]))
	} else {
		if err := checkNul(data); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
			return nil, nil, err
		}
		cdata = C.CString(string(data))
		defer C.free(unsafe.Pointer(cdata))
	}
	if parseOptions&ParseNoState != 0 && parseOptions&ParseOnly == 0 {
		validateOptions |= ValidateNoState
	}
	if collect {
		defer collectErrors(c.ctx)()
	}
	var tree *C.struct_lyd_node
	rc := C.lyd_parse_data_mem(c.ctx, cdata, format.c(), C.uint32_t(parseOptions), C.uint32_t(validateOptions), &tree) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	runtime.KeepAlive(keepAlive)
	if rc != C.LY_SUCCESS {
		if collect && rc == C.LY_EVALID {
			diagnostics, err := readDiagnostics(c.ctx, true)
			return nil, diagnostics, err
		}
		return nil, nil, lyError(c.ctx, "parse data", int(rc))
	}
	// Successful validation can produce an empty datastore. Preserve the
	// legacy Parse null-tree check outside configuration-only validation.
	if tree == nil && !collect && validateOptions&ValidateNoState == 0 {
		return nil, nil, fmt.Errorf("parse data returned a null tree")
	}
	return newRawDataTree(tree, c, c.ctx), nil, nil
}

// ParseOp parses an RPC, action, or notification document.
func (c *RawContext) ParseOp(format Format, opType OpType, data []byte) (*RawDataTree, error) {
	defer pinToOSThread()()
	if err := c.acquire(); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return nil, err
	}
	defer c.release()
	defer c.holdSchema()()
	if err := checkNul(data); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return nil, err
	}
	cdata := C.CString(string(data))
	defer C.free(unsafe.Pointer(cdata))

	var in *C.struct_ly_in
	rc := C.ly_in_new_memory(cdata, &in) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(c.ctx, "ly_in_new_memory", int(rc))
	}
	defer C.ly_in_free(in, 0)

	var tree *C.struct_lyd_node
	var op *C.struct_lyd_node
	rc = C.lyd_parse_op(c.ctx, nil, in, format.c(), opType.c(), 0, &tree, &op) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(c.ctx, "parse op", int(rc))
	}
	// Return the full parsed tree so a nested action/notification keeps its
	// ancestor context (parent containers + list keys identifying the target),
	// per RFC 7950 §7.15.2 and matching the yanglint oracle. `op` is the
	// operation node only; fall back to it when there is no wrapping tree.
	node := tree
	if node == nil {
		node = op
	}
	if node == nil {
		return nil, fmt.Errorf("parse op returned no tree")
	}
	return newRawDataTree(node, c, c.ctx), nil
}

// NewData creates an empty in-memory data tree tied to this context. If called
// after (or concurrently with) Close, it still returns a closable tree shell
// for API compatibility, but operations that require the libyang context fail
// with ErrContextClosed.
func (c *RawContext) NewData() *RawDataTree {
	defer pinToOSThread()()
	// Route through acquire/release like every other RawContext entry point:
	// a successful acquire holds live > 0, so destroyCtx cannot write c.ctx
	// while we read it, and the tree's own retain lands before our release.
	if err := c.acquire(); err != nil { //nolint:gocritic // uncheckedInlineErr false positive on cgo-rewritten body
		return newRawDataTree(nil, c, nil)
	}
	defer c.release()
	defer c.holdSchema()()
	return newRawDataTree(nil, c, c.ctx)
}

// RawDataTree owns a libyang lyd_node tree. It keeps its owning RawContext
// alive so the context is never finalized while the tree is reachable.
// The ctx pointer is cached so mutation operations on an empty or detached
// tree can pass it to libyang without a public accessor on RawContext.
// Free with Close (finalizer backstop).
type RawDataTree struct {
	tree     *C.struct_lyd_node
	owner    *RawContext
	ctx      *C.struct_ly_ctx
	gen      uint64
	released int32 // free/release performed (exactly-once, atomic)
}

func newRawDataTree(tree *C.struct_lyd_node, owner *RawContext, ctx *C.struct_ly_ctx) *RawDataTree {
	owner.retain()
	owner.freeze()
	t := &RawDataTree{tree: tree, owner: owner, ctx: ctx}
	runtime.SetFinalizer(t, (*RawDataTree).finalize)
	return t
}

func (t *RawDataTree) requireContext() error {
	if t == nil || t.ctx == nil || atomic.LoadInt32(&t.released) != 0 {
		return ErrContextClosed
	}
	return nil
}

// NewPath creates or updates a node at `path`. A nil `value` creates an inner
// node (container/list); a non-nil value sets a leaf or leaf-list. `options`
// is a bitmask of NewPathUpdate/NewPathOutput/NewPathOpaque.
func (t *RawDataTree) NewPath(path string, value *string, options uint32) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return ctxErr
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))

	var cvalue *C.char
	if value != nil {
		cvalue = C.CString(*value)
		defer C.free(unsafe.Pointer(cvalue))
	}

	var newParent, newNode *C.struct_lyd_node
	rc := C.lyd_new_path2(
		t.tree,
		t.ctx,
		cpath,
		unsafe.Pointer(cvalue),
		0, // value_size_bits: 0 for 0-terminated string values
		0, // any_hints
		C.uint32_t(options),
		&newParent,
		&newNode, //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	)
	if rc != C.LY_SUCCESS {
		if rc != C.LY_EEXIST { // returned before any change
			t.changed()
		}
		return lyError(t.ctx, "new path", int(rc))
	}

	err := refuseOtherSide(newParent, options)
	if err != nil {
		return err
	}

	// Re-anchor the canonical first sibling. libyang may insert a new top-level
	// node before the previous root, and an empty tree starts with t.tree == nil.
	if t.tree == nil {
		anchor := newParent
		if anchor == nil {
			anchor = newNode
		}
		if anchor != nil {
			t.tree = C.lyd_first_sibling(anchor)
		}
	} else {
		t.tree = C.lyd_first_sibling(t.tree)
	}
	if rc := C.cam_keep_annotations(newNode); rc != C.LY_SUCCESS {
		err := lyError(t.ctx, "new path", int(rc))
		delNode := newParent
		if delNode == nil {
			delNode = newNode
		}
		t.reanchorBeforeDetach(delNode)
		C.lyd_free_tree(delNode)
		t.incrementGen()
		return err
	}
	for cur := newNode; cur != nil; {
		next := C.cam_lyd_parent(cur)
		if cur == newParent {
			next = nil
		}
		t.removeReplaced(cur)
		if rc := C.cam_promote_anyxml_meta(cur); rc != C.LY_SUCCESS {
			t.changed()
			return lyError(t.ctx, "new path", int(rc))
		}
		cur = next
	}

	t.incrementGen()
	return nil
}

// removeReplaced removes the nodes that a new one replaces.
func (t *RawDataTree) removeReplaced(added *C.struct_lyd_node) {
	for old := C.cam_replaced(added); old != nil; old = C.cam_replaced(added) {
		t.reanchorBeforeDetach(old)
		C.lyd_free_tree(old)
	}
}

// SetValue changes the value of an existing leaf or leaf-list.
// It returns true if the value (or default flag) changed, false if the value
// was identical. A non-leaf/leaf-list target or missing path returns an error.
func (t *RawDataTree) SetValue(path, value string) (bool, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return false, ctxErr
	}
	node, ok, err := t.findNode(path)
	if err != nil {
		return false, err
	}
	if !ok || !nodeIsTerm(node) {
		return false, fmt.Errorf("set_value target is not a leaf/leaf-list: %q", path)
	}
	cvalue := C.CString(value)
	defer C.free(unsafe.Pointer(cvalue))

	rc := C.lyd_change_term(node, cvalue)
	switch rc {
	case C.LY_SUCCESS, C.LY_EEXIST:
		C.cam_check_entry(node)
		if node.schema.nodetype == C.LYS_LEAFLIST {
			t.removeReplaced(node)
		}
		// LY_EEXIST means same value but default flag cleared: a real state change.
		// An entry with a new key or value can move, also the first one of the tree.
		t.changed()
		return true, nil
	case C.LY_ENOT:
		// Identical value: deliberate no-op; do NOT bump the generation.
		return false, nil
	default:
		return false, lyError(t.ctx, "set value", int(rc))
	}
}

// RemovePath removes and frees the subtree at `path`.
func (t *RawDataTree) RemovePath(path string) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return ctxErr
	}
	node, ok, err := t.findNode(path)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("path not found: %q", path)
	}
	// libyang's lyd_free_tree silently refuses to free a list key (it logs and
	// returns void), which would make this a false success that still bumps the
	// generation. Reject key leaves deterministically before touching the tree —
	// the caller must remove the list entry, not its key.
	if node.schema != nil &&
		uint16(node.schema.nodetype) == C.LYS_LEAF &&
		(uint16(node.schema.flags)&uint16(C.LYS_KEY)) != 0 &&
		C.cam_lyd_parent(node) != nil {
		return fmt.Errorf("cannot remove a list key %q; remove the list entry instead", path)
	}
	t.reanchorBeforeDetach(node)
	C.lyd_free_tree(node)
	t.incrementGen()
	return nil
}

// reanchorBeforeDetach updates t.tree so it does not point at a node that is
// about to be freed or unlinked. Must run BEFORE the detach/free call.
func (t *RawDataTree) reanchorBeforeDetach(node *C.struct_lyd_node) {
	if t.tree == nil {
		return
	}
	root := C.lyd_first_sibling(t.tree)
	if root == node {
		// The target is the current root; the new root is its next sibling,
		// which may be nil (tree becomes empty).
		t.tree = node.next
	} else {
		t.tree = root
	}
}

// UnlinkPath detaches the subtree at `path` and returns it as an owned tree.
// The detached tree shares the source context and must be freed by the caller.
func (t *RawDataTree) UnlinkPath(path string) (*RawDataTree, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	node, ok, err := t.findNode(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("path not found: %q", path)
	}
	if rc := C.cam_check_unlink_tree(node); rc != C.LY_SUCCESS {
		return nil, lyError(t.ctx, "unlink path", int(rc))
	}
	oldTree := t.tree
	t.reanchorBeforeDetach(node)
	if rc := C.lyd_unlink_tree(node); rc != C.LY_SUCCESS {
		t.tree = oldTree
		return nil, lyError(t.ctx, "unlink path", int(rc))
	}
	t.incrementGen()
	C.cam_mark_tree(node, 0)
	// The detached node becomes a fresh tree with exactly one owner/finalizer.
	detached := newRawDataTree(node, t.owner, t.ctx)
	return detached, nil
}

// AddDefaults adds implicit/default nodes to the tree.
func (t *RawDataTree) AddDefaults(options uint32) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return ctxErr
	}
	rc := C.lyd_new_implicit_all(&t.tree, t.ctx, C.uint32_t(options), nil) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	// An implicit node may be inserted before the current first sibling;
	// re-anchor so serialize and Close see the canonical root.
	t.changed()
	if rc != C.LY_SUCCESS {
		return lyError(t.ctx, "add defaults", int(rc))
	}
	return nil
}

// retain records one more data tree/diff that must be freed before the libyang
// context can be destroyed.
func (c *RawContext) retain() {
	if c != nil {
		atomic.AddInt64(&c.live, 1)
	}
}

// acquire registers an in-flight cgo operation against this context,
// failing once Close has been requested. Paired with release(); prevents
// ly_ctx_destroy while an operation is executing on c.ctx.
//
// The gate reads only atomics: destroyCtx writes c.ctx concurrently with a
// racing Close, so a plain c.ctx read here would be a data race. destroyed==1
// implies the pointer is gone; closeReq==1 covers every path that can lead
// there while the context is still reachable.
func (c *RawContext) acquire() error {
	if c == nil || atomic.LoadInt32(&c.closeReq) == 1 || atomic.LoadInt32(&c.destroyed) == 1 {
		return ErrContextClosed
	}
	atomic.AddInt64(&c.live, 1)
	if atomic.LoadInt32(&c.closeReq) == 1 {
		// Close raced us and may have destroyed the ctx (it saw live==0
		// before our increment). Back out and report closed.
		c.release()
		return ErrContextClosed
	}
	return nil
}

// holdSchema keeps module loads out while a tree-creating call reads the
// compiled schema; call the returned func when the call is done. Before the
// first tree exists it holds loadMu shared, so the call and a racing load are
// ordered. Once frozen, no load can start, so it reads only the atomic.
func (c *RawContext) holdSchema() func() {
	if atomic.LoadInt32(&c.frozen) == 1 {
		return func() {}
	}
	c.loadMu.RLock()
	return c.loadMu.RUnlock
}

// freeze permanently refuses module loads. newRawDataTree calls it for every
// tree, so the first tree ParseData, ParseOp, or NewData creates sets it while
// holdSchema is held; later trees (Duplicate, UnlinkPath, ...) find it set.
func (c *RawContext) freeze() {
	if c != nil {
		atomic.StoreInt32(&c.frozen, 1)
	}
}

// beginLoad admits a module load, or returns ErrContextFrozen once a data tree
// exists. On success the caller holds loadMu exclusively until unlock, so no
// tree can be created while libyang (re)compiles the schema.
func (c *RawContext) beginLoad() (unlock func(), err error) {
	c.loadMu.Lock()
	if atomic.LoadInt32(&c.frozen) == 1 {
		c.loadMu.Unlock()
		return nil, ErrContextFrozen
	}
	return c.loadMu.Unlock, nil
}

// release records that a data tree/diff has been freed. If Close was requested
// and this was the last outstanding tree, the context is destroyed now — never
// before its data, which would use-after-free the schema/dictionary.
func (c *RawContext) release() {
	if c == nil {
		return
	}
	if atomic.AddInt64(&c.live, -1) == 0 && atomic.LoadInt32(&c.closeReq) == 1 {
		c.destroyCtx()
	}
}

// destroyCtx calls ly_ctx_destroy exactly once. Sequentially-consistent atomics
// guarantee that exactly one of Close/release observes the (live==0, closeReq)
// condition, and the CAS makes the destroy itself idempotent.
func (c *RawContext) destroyCtx() {
	if atomic.CompareAndSwapInt32(&c.destroyed, 0, 1) {
		if c.ctx != nil {
			C.ly_ctx_destroy(c.ctx)
			c.ctx = nil
		}
	}
}

// Close requests destruction of the context and cancels the finalizer. The
// actual ly_ctx_destroy is deferred until every data tree/diff from this
// context has been freed, so a caller may Close the context before its trees
// are collected without a use-after-free. After Close, SetSearchPath,
// LoadModule, LoadModuleFromPath, ParseData, and ParseOp return
// ErrContextClosed. Idempotent.
func (c *RawContext) Close() {
	defer pinToOSThread()()
	runtime.SetFinalizer(c, nil)
	atomic.StoreInt32(&c.closeReq, 1)
	if atomic.LoadInt64(&c.live) == 0 {
		c.destroyCtx()
	}
}

// finalize is the GC backstop. A live tree keeps its owner reachable and each
// tree finalizer KeepAlives the owner across its free, so by the time the
// context itself becomes finalizable all its trees are already freed.
func (c *RawContext) finalize() {
	c.destroyCtx()
}

// Generation returns the current mutation counter. UserOrderedList compares
// against this value to detect a stale handle.
func (t *RawDataTree) Generation() uint64 {
	defer pinToOSThread()()
	if t == nil {
		return 0
	}
	return t.gen
}

// changed refreshes the root and invalidates all borrowed handles. Call it after
// an operation that can insert, replace or free nodes, also if it failed: it can
// have done so before the error.
func (t *RawDataTree) changed() {
	if t.tree != nil {
		t.tree = C.lyd_first_sibling(t.tree)
	}
	t.incrementGen()
}

func (t *RawDataTree) incrementGen() {
	if t != nil {
		t.gen++
	}
}

// Duplicate creates a deep, independent copy of the whole sibling chain.
func (t *RawDataTree) Duplicate() (*RawDataTree, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	if t.tree == nil {
		return newRawDataTree(nil, t.owner, t.ctx), nil
	}
	first := C.lyd_first_sibling(t.tree)
	var out *C.struct_lyd_node
	rc := C.lyd_dup_siblings(first, nil, C.uint32_t(C.LYD_DUP_RECURSIVE|C.LYD_DUP_WITH_FLAGS), &out) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(t.ctx, "duplicate", int(rc))
	}
	if out != nil {
		out = C.lyd_first_sibling(out)
	}
	return newRawDataTree(out, t.owner, t.ctx), nil
}

// lyError builds a Go error from libyang's last logged error (message +
// error-app-tag) for the given context, falling back to the raw return code.
func lyError(ctx *C.struct_ly_ctx, op string, rc int) error {
	if ctx != nil {
		if item := C.ly_err_first(ctx); item != nil && item.msg != nil {
			msg := C.GoString(item.msg)
			tag := ""
			if item.apptag != nil {
				tag = C.GoString(item.apptag)
			}
			C.ly_err_clean(ctx, nil)
			if tag != "" {
				return fmt.Errorf("%s: %s [error-app-tag=%s]", op, msg, tag)
			}
			return fmt.Errorf("%s: %s", op, msg)
		}
	}
	if rc != 0 {
		return fmt.Errorf("%s failed: rc=%d", op, rc)
	}
	return fmt.Errorf("%s failed", op)
}

// Serialize prints the whole tree to bytes in one cgo call. The libyang printer
// walks the sibling chain in order, so element order is structural.
// serializeNode prints a libyang node to a textual format. When emptyIsError, a
// null printer result is an error (the data-tree contract); otherwise it yields
// nil bytes (the diff contract). Callers handle a nil tree before delegating.
func serializeNode(ctx *C.struct_ly_ctx, tree *C.struct_lyd_node, format Format, options uint32, emptyIsError bool) ([]byte, error) {
	if format == FormatLYB {
		return serializeNodeLYB(ctx, tree, options)
	}
	if format == FormatJSONIETF {
		options |= PrintEmptyCont
	}
	var out *C.char
	rc := C.lyd_print_mem(&out, tree, format.c(), C.uint32_t(options)) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(ctx, "serialize", int(rc))
	}
	if out == nil {
		if emptyIsError {
			return nil, fmt.Errorf("lyd_print_mem returned null")
		}
		return nil, nil
	}
	defer C.free(unsafe.Pointer(out))
	return []byte(C.GoString(out)), nil
}

// serializeNodeLYB prints a libyang node to LYB bytes using the length-aware
// output handler. LYB may contain embedded NULs, so it cannot use lyd_print_mem.
func serializeNodeLYB(ctx *C.struct_ly_ctx, tree *C.struct_lyd_node, options uint32) ([]byte, error) {
	// lyd_print_all auto-includes siblings and rejects the SIBLINGS flag.
	options &^= PrintWithSiblings
	var buf *C.char
	var out *C.struct_ly_out
	rc := C.ly_out_new_memory(&buf, 0, &out) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(ctx, "ly_out_new_memory", int(rc))
	}
	first := C.lyd_first_sibling(tree)
	rc = C.lyd_print_all(out, first, C.LYD_LYB, C.uint32_t(options))
	if rc != C.LY_SUCCESS {
		C.ly_out_free(out, nil, 1)
		return nil, lyError(ctx, "lyd_print_all", int(rc))
	}
	length := C.ly_out_printed(out)
	var b []byte
	if length > 0 {
		b = C.GoBytes(unsafe.Pointer(buf), C.int(length))
	}
	C.ly_out_free(out, nil, 1)
	return b, nil
}

// Serialize prints the whole tree to bytes in the given format via lyd_print,
// treating an empty tree as an error.
func (t *RawDataTree) Serialize(format Format, options uint32) ([]byte, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	return serializeNode(t.ctx, t.tree, format, options, true)
}

// SerializeLYB prints the whole tree to LYB bytes.
func (t *RawDataTree) SerializeLYB(options uint32) ([]byte, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	return serializeNodeLYB(t.ctx, t.tree, options)
}

// Validate validates the whole tree.
func (t *RawDataTree) Validate(options uint32) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return ctxErr
	}
	rc := C.lyd_validate_all(&t.tree, t.ctx, C.uint32_t(options), nil) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	// Validation may insert defaults and remove nodes.
	t.changed()
	if rc != C.LY_SUCCESS {
		return lyError(t.ctx, "validate", int(rc))
	}
	return nil
}

// RawDiagnostic is one structured validation diagnostic from libyang.
type RawDiagnostic struct {
	Message    string
	DataPath   string // "" == absent
	SchemaPath string // "" == absent
	AppTag     string // "" == absent
	VecodeStr  string // "" == absent
}

// RawNode is a borrowed handle to one node of a tree. It holds the node itself,
// because two nodes can print the same path: the entries of a list whose key is
// the number 1 or the string "1". Every change of the tree can free nodes, so
// a handle is only valid in the generation in which it was made.
type RawNode struct {
	tree *RawDataTree
	node *C.struct_lyd_node
	path string
	gen  uint64
}

func (t *RawDataTree) rawNode(node *C.struct_lyd_node, path string) RawNode {
	return RawNode{tree: t, node: node, path: path, gen: t.gen}
}

// Path returns the canonical path of the node.
func (n RawNode) Path() string { return n.path }

// Fresh reports whether the tree has not changed since the handle was made.
func (n RawNode) Fresh() bool { return n.tree != nil && n.tree.gen == n.gen }

func (n RawNode) check() error {
	err := n.tree.requireContext()
	if err != nil {
		return err
	}
	if !n.Fresh() {
		return errors.New("stale node handle")
	}
	return nil
}

// checkData also rejects an opaque node. It has no value or children of the
// schema, and the lists of children and siblings leave it out.
func (n RawNode) checkData() error {
	err := n.check()
	if err == nil && n.node.schema == nil {
		err = fmt.Errorf("opaque node has no schema: %q", n.path)
	}
	return err
}

// Name returns the name of the node without a prefix.
func (n RawNode) Name() (string, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err := n.check()
	if err != nil {
		return "", err
	}
	return C.GoString(C.cam_lyd_name(n.node)), nil
}

// Children returns the immediate children in declaration order.
func (n RawNode) Children() ([]RawNode, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err := n.checkData()
	if err != nil {
		return nil, err
	}
	return n.tree.collectSiblings(C.cam_lyd_child(n.node), nil), nil
}

// Siblings returns the node and all its siblings in declaration order.
func (n RawNode) Siblings() ([]RawNode, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err := n.checkData()
	if err != nil {
		return nil, err
	}
	return n.tree.collectSiblings(C.lyd_first_sibling(n.node), nil), nil
}

// Instances returns all entries of the list or leaf-list of the node in order.
func (n RawNode) Instances() ([]RawNode, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err := n.checkData()
	if err != nil {
		return nil, err
	}
	return n.tree.collectSiblings(C.lyd_first_sibling(n.node), n.node.schema), nil
}

// ValueStr returns the canonical value string of a leaf or leaf-list node.
// For non-term nodes it returns ("", false, nil).
func (n RawNode) ValueStr() (value string, ok bool, err error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err = n.checkData()
	if err != nil {
		return "", false, err
	}
	value, ok = nodeValueStrDirect(n.node)
	return value, ok, nil
}

// ValueType returns the base type of the value of a leaf or leaf-list node, and
// the fraction digits of a decimal64. In a union, this is the member type that
// accepted the value.
func (n RawNode) ValueType() (base RawBaseType, fractionDigits uint8, err error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err = n.checkData()
	if err != nil {
		return RawBaseTypeUnknown, 0, err
	}
	if !nodeIsTerm(n.node) {
		return RawBaseTypeUnknown, 0, errors.New("node has no value")
	}
	typ := C.cam_value_type(n.node)
	if typ.basetype == C.LY_TYPE_DEC64 {
		fractionDigits = uint8((*C.struct_lysc_type_dec)(unsafe.Pointer(typ)).fraction_digits)
	}
	return baseTypeFromRaw(uint32(typ.basetype)), fractionDigits, nil
}

// IsKey reports whether the node is a key of its list.
func (n RawNode) IsKey() (bool, error) {
	defer pinToOSThread()()
	err := n.checkData()
	if err != nil {
		return false, err
	}
	defer runtime.KeepAlive(n.tree)
	schema := n.node.schema
	return uint16(schema.nodetype) == C.LYS_LEAF && uint16(schema.flags)&uint16(C.LYS_KEY) != 0, nil
}

// IsDefault reports whether the node was created from a default value.
func (n RawNode) IsDefault() (bool, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err := n.checkData()
	if err != nil {
		return false, err
	}
	return (n.node.flags & C.LYD_DEFAULT) != 0, nil
}

// SchemaPtr returns the compiled schema pointer of the node. An opaque node has
// none.
func (n RawNode) SchemaPtr() (ptr unsafe.Pointer, ok bool, err error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(n.tree)
	err = n.check()
	if err != nil {
		return nil, false, err
	}
	return unsafe.Pointer(n.node.schema), n.node.schema != nil, nil
}

// FindNode resolves a data path to a node. A soft miss returns ok=false and a nil error.
func (t *RawDataTree) FindNode(path string) (RawNode, bool, error) {
	node, ok, err := t.findNode(path)
	if err != nil || !ok {
		return RawNode{}, false, err
	}
	return t.rawNode(node, t.canonicalPath(path, node)), true, nil
}

// TryFindNode probes a data path without logging libyang error diagnostics.
func (t *RawDataTree) TryFindNode(path string) (RawNode, bool) {
	node, ok := t.tryFindNode(path)
	if !ok {
		return RawNode{}, false
	}
	return t.rawNode(node, t.canonicalPath(path, node)), true
}

// RootNodes returns the top-level sibling chain in declaration order.
func (t *RawDataTree) RootNodes() ([]RawNode, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	return t.collectSiblings(C.lyd_first_sibling(t.tree), nil), nil
}

// collectSiblings returns the nodes from first on, or only those of one schema node.
func (t *RawDataTree) collectSiblings(first *C.struct_lyd_node, only *C.struct_lysc_node) []RawNode {
	var out []RawNode
	for cur := first; cur != nil; cur = cur.next {
		// Skip opaque / schema-less nodes (produced only under Opaque parse mode)
		// to match the adapter contract, which gates children/siblings/roots on
		// the node having a schema name.
		if cur.schema == nil || only != nil && cur.schema != only {
			continue
		}
		if path := lydPathStd(cur); path != "" {
			out = append(out, t.rawNode(cur, path))
		}
	}
	return out
}

// Select evaluates an XPath against the tree and returns every matched node in
// document order. The set is materialized in one cgo pass.
func (t *RawDataTree) Select(xpath string) ([]RawNode, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	cxpath := C.CString(xpath)
	defer C.free(unsafe.Pointer(cxpath))
	var set *C.struct_ly_set
	if t.tree == nil {
		// The data evaluator needs a root node. Check the XPath against the
		// schema for diagnostics, then discard any schema matches.
		rc := C.lys_find_xpath(t.ctx, nil, cxpath, 0, &set) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
		if rc != C.LY_SUCCESS {
			return nil, lyError(t.ctx, "xpath", int(rc))
		}
		C.ly_set_free(set, (*[0]byte)(nil))
		return nil, nil
	}
	rc := C.lyd_find_xpath(t.tree, cxpath, &set) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(t.ctx, "xpath", int(rc))
	}
	if set == nil {
		return nil, nil
	}
	count := uint64(set.count)
	nodes := make([]RawNode, 0, count)
	for i := uint64(0); i < count; i++ {
		node := C.cam_set_dnode(set, C.uint32_t(i))
		if node == nil {
			continue
		}
		if path := lydPathStd(node); path != "" {
			nodes = append(nodes, t.rawNode(node, path))
		}
	}
	C.ly_set_free(set, (*[0]byte)(nil))
	return nodes, nil
}

// ValidateCollect validates the tree and returns every diagnostic libyang produced.
// It sets LY_LOSTORE so the full ly_err_item linked list is preserved.
func (t *RawDataTree) ValidateCollect(options uint32) ([]RawDiagnostic, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}

	defer collectErrors(t.ctx)()
	rc := C.lyd_validate_all(&t.tree, t.ctx, C.uint32_t(options), nil) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	// Preserve Validate's existing list, including any engine warnings.
	return t.validationResult(rc, false)
}

// Validation can replace or free nodes even on failure. Refresh the root and
// invalidate all outstanding handles before processing the result.
func (t *RawDataTree) validationResult(rc C.LY_ERR, errorsOnly bool) ([]RawDiagnostic, error) {
	t.changed()

	if rc == C.LY_SUCCESS {
		return nil, nil
	}
	if rc != C.LY_EVALID {
		return nil, lyError(t.ctx, "validate", int(rc))
	}

	return readDiagnostics(t.ctx, errorsOnly)
}

// The caller must stay on its pinned OS thread until cleanup. This isolates
// collection from both concurrent parses and other trees on the same context.
func collectErrors(ctx *C.struct_ly_ctx) func() {
	prev := C.cam_collect_errors()
	C.ly_err_clean(ctx, nil)
	return func() {
		C.ly_err_clean(ctx, nil)
		C.ly_temp_log_options(prev)
	}
}

func readDiagnostics(ctx *C.struct_ly_ctx, errorsOnly bool) ([]RawDiagnostic, error) {
	if C.cam_collection_intact() == 0 {
		return nil, fmt.Errorf("libyang lost diagnostic collection during validation, rebuild the native archives")
	}
	var out []RawDiagnostic
	for item := C.ly_err_first(ctx); item != nil; item = item.next {
		if errorsOnly && item.level != C.LY_LLERR {
			continue
		}
		out = append(out, RawDiagnostic{
			Message:    cgoString(item.msg),
			DataPath:   cgoString(item.data_path),
			SchemaPath: cgoString(item.schema_path),
			AppTag:     cgoString(item.apptag),
			VecodeStr:  cgoString(C.ly_strvecode(item.vecode)),
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("validation failed (LY_EVALID) but libyang produced no retrievable diagnostics")
	}
	return out, nil
}

func nodeIsTerm(node *C.struct_lyd_node) bool {
	if node == nil || node.schema == nil {
		return false
	}
	nt := uint16(node.schema.nodetype)
	return nt == C.LYS_LEAF || nt == C.LYS_LEAFLIST
}

func lydPathStd(node *C.struct_lyd_node) string {
	if node == nil {
		return ""
	}
	p := C.lyd_path(node, C.LYD_PATH_STD, nil, 0)
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}

func cgoString(p *C.char) string {
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

// UserOrderedListAt returns a positional handle to the `ordered-by user` list
// whose entries live under the parent of the node at `path`.
func (t *RawDataTree) UserOrderedListAt(path string) (*RawUserOrderedList, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	node, ok, err := t.findNode(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("path not found: %q", path)
	}
	return &RawUserOrderedList{owner: t, entry: node}, nil
}

// Close frees the tree immediately and cancels the finalizer.
func (t *RawDataTree) Close() {
	defer pinToOSThread()()
	runtime.SetFinalizer(t, nil)
	t.incrementGen()
	t.finalize()
}

// intoRaw releases ownership of the underlying node without freeing it (used
// when the node is handed to libyang via an insert). The node is reparented
// into another tree of the same context, so this shell releases its context
// retain (its finalizer will not run).
func (t *RawDataTree) intoRaw() *C.struct_lyd_node {
	runtime.SetFinalizer(t, nil)
	node := t.tree
	t.tree = nil
	t.incrementGen()
	if atomic.CompareAndSwapInt32(&t.released, 0, 1) {
		t.owner.release()
	}
	return node
}

func (t *RawDataTree) finalize() {
	if !atomic.CompareAndSwapInt32(&t.released, 0, 1) {
		return
	}
	defer runtime.KeepAlive(t.owner)
	if t.tree != nil {
		C.lyd_free_all(t.tree)
		t.tree = nil
	}
	// Release after the free so the context (and its schema/dictionary) is still
	// alive while lyd_free_all runs; this may now destroy a Close-pending context.
	t.owner.release()
}

// Merge merges source into this tree in place.
// Flags are always 0; source is borrowed and never modified or freed by libyang.
func (t *RawDataTree) Merge(source *RawDataTree) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	defer runtime.KeepAlive(source)
	defer runtime.KeepAlive(source.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return ctxErr
	}
	sourceErr := source.requireContext()
	if sourceErr != nil {
		return sourceErr
	}
	// Passing two different ly_ctx to libyang is undefined behavior; guard at
	// the raw layer to match the adapter contract.
	if t.ctx != source.ctx {
		return fmt.Errorf("merge requires both trees to share the same context")
	}
	sourceFirst := C.lyd_first_sibling(source.tree)
	if err := t.checkSides("merge", sourceFirst, false); err != nil {
		return err
	}
	var backup *C.struct_lyd_node
	if t.tree != nil {
		if rc := C.lyd_dup_siblings(C.lyd_first_sibling(t.tree), nil, C.uint32_t(C.LYD_DUP_RECURSIVE|C.LYD_DUP_WITH_FLAGS), &backup); rc != C.LY_SUCCESS { //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
			return lyError(t.ctx, "merge", int(rc))
		}
		C.cam_mark_target_meta_opaq(C.lyd_first_sibling(t.tree))
	}
	rc := C.lyd_merge_siblings(&t.tree, sourceFirst, 0) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc == C.LY_SUCCESS && t.tree != nil {
		rc = C.cam_promote_tree_meta(C.lyd_first_sibling(t.tree))
	}
	if rc != C.LY_SUCCESS {
		err := lyError(t.ctx, "merge", int(rc))
		if t.tree != nil {
			C.lyd_free_siblings(C.lyd_first_sibling(t.tree))
		}
		if backup != nil {
			backup = C.lyd_first_sibling(backup)
		}
		t.tree = backup
		t.changed()
		return err
	}
	if backup != nil {
		C.lyd_free_siblings(C.lyd_first_sibling(backup))
	}
	t.changed()
	return nil
}

// MergeTypeConflictPath returns the path of any explicit leaf in both trees
// whose settled union member types differ despite identical canonical text.
func (t *RawDataTree) MergeTypeConflictPath(source *RawDataTree) (string, bool) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	defer runtime.KeepAlive(source)
	defer runtime.KeepAlive(source.owner)
	if t == nil || source == nil || t.tree == nil || source.tree == nil {
		return "", false
	}
	node := C.cam_merge_type_conflict(C.lyd_first_sibling(t.tree), C.lyd_first_sibling(source.tree))
	if node == nil {
		return "", false
	}
	return lydPathStd(node), true
}

// DiffApply applies a diff tree to this tree in place.
func (t *RawDataTree) DiffApply(diff *RawDataDiff) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	defer runtime.KeepAlive(diff)
	defer runtime.KeepAlive(diff.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return ctxErr
	}
	if diff.ctx == nil {
		return ErrContextClosed
	}
	// Passing two different ly_ctx to libyang is undefined behavior; guard at the
	// raw layer to match Merge and Diff.
	if t.ctx != diff.ctx {
		return fmt.Errorf("diff apply requires the diff and tree to share the same context")
	}
	if err := t.checkSides("diff apply", diff.tree, true); err != nil {
		return err
	}
	rc := C.lyd_diff_apply_all(&t.tree, diff.tree) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	t.changed()
	if rc != C.LY_SUCCESS {
		return lyError(t.ctx, "diff apply", int(rc))
	}
	return nil
}

// Diff computes the yang-patch-shaped diff from this tree to another.
func (t *RawDataTree) Diff(other *RawDataTree, defaults bool) (*RawDataDiff, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(t)
	defer runtime.KeepAlive(t.owner)
	defer runtime.KeepAlive(other)
	defer runtime.KeepAlive(other.owner)
	ctxErr := t.requireContext()
	if ctxErr != nil {
		return nil, ctxErr
	}
	otherErr := other.requireContext()
	if otherErr != nil {
		return nil, otherErr
	}
	// Passing two different ly_ctx to libyang is undefined behavior; guard at
	// the raw layer to match the adapter contract.
	if t.ctx != other.ctx {
		return nil, fmt.Errorf("diff requires both trees to share the same context")
	}
	var options C.uint16_t
	if defaults {
		options = C.uint16_t(C.LYD_DIFF_DEFAULTS)
	}
	first := C.lyd_first_sibling(t.tree)
	second := C.lyd_first_sibling(other.tree)
	var diff *C.struct_lyd_node
	rc := C.lyd_diff_siblings(first, second, options, &diff) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	if rc != C.LY_SUCCESS {
		return nil, lyError(t.ctx, "diff", int(rc))
	}
	if diff == nil {
		return nil, nil
	}
	return newRawDataDiff(diff, t.owner, t.ctx), nil
}

// RawDiffOp is the operation carried on a diff-tree node.
type RawDiffOp int

// Diff operations carried on a diff-tree node, mirroring libyang's
// yang:operation metadata values.
const (
	RawDiffOpCreate RawDiffOp = iota
	RawDiffOpDelete
	RawDiffOpReplace
	RawDiffOpNone
)

// RawDiffEdit is one materialized diff edit.
type RawDiffEdit struct {
	Op            RawDiffOp
	Path          string
	Value         string
	ValueOK       bool
	OldValue      string // of a leaf with another value
	OldValueOK    bool
	IsUserOrdered bool
}

// RawDataDiff owns a yang-patch-shaped diff tree returned by RawDataTree.Diff.
type RawDataDiff struct {
	tree     *C.struct_lyd_node
	owner    *RawContext
	ctx      *C.struct_ly_ctx
	released int32 // free/release performed (exactly-once, atomic)
}

func newRawDataDiff(tree *C.struct_lyd_node, owner *RawContext, ctx *C.struct_ly_ctx) *RawDataDiff {
	owner.retain()
	d := &RawDataDiff{tree: tree, owner: owner, ctx: ctx}
	runtime.SetFinalizer(d, (*RawDataDiff).finalize)
	return d
}

// Close frees the diff tree immediately and cancels the finalizer.
func (d *RawDataDiff) Close() {
	defer pinToOSThread()()
	runtime.SetFinalizer(d, nil)
	d.finalize()
}

func (d *RawDataDiff) finalize() {
	if !atomic.CompareAndSwapInt32(&d.released, 0, 1) {
		return
	}
	defer runtime.KeepAlive(d.owner)
	if d.tree != nil {
		C.lyd_free_all(d.tree)
		d.tree = nil
	}
	d.owner.release()
}

// Serialize prints the diff tree to bytes.
func (d *RawDataDiff) Serialize(format Format, options uint32) ([]byte, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(d)
	defer runtime.KeepAlive(d.owner)
	if d.tree == nil {
		return nil, nil
	}
	return serializeNode(d.ctx, d.tree, format, options, false)
}

// SerializeLYB prints the diff tree to LYB bytes.
func (d *RawDataDiff) SerializeLYB(options uint32) ([]byte, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(d)
	defer runtime.KeepAlive(d.owner)
	if d.tree == nil {
		return nil, nil
	}
	return serializeNodeLYB(d.ctx, d.tree, options)
}

// Edits materializes all diff edits in one pre-order walk of the diff tree.
func (d *RawDataDiff) Edits() ([]RawDiffEdit, error) {
	defer pinToOSThread()()
	defer runtime.KeepAlive(d)
	defer runtime.KeepAlive(d.owner)
	yangMod := C.ly_ctx_get_module_implemented(d.ctx, C.cam_cstr_yang())
	if yangMod == nil {
		return nil, fmt.Errorf("yang module is not implemented in context")
	}
	var out []RawDiffEdit
	if err := d.collectEdits(d.tree, yangMod, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *RawDataDiff) collectEdits(node *C.struct_lyd_node, yangMod *C.struct_lys_module, out *[]RawDiffEdit) error {
	cur := node
	for cur != nil {
		op, err := d.inheritedOp(cur, yangMod)
		if err != nil {
			return err
		}
		schema := cur.schema
		isKey := schema != nil && (uint32(schema.flags)&uint32(C.LYS_KEY)) != 0
		if op != RawDiffOpNone && !isKey {
			path := lydPathStd(cur)
			if path == "" {
				return fmt.Errorf("lyd_path returned null")
			}
			var value string
			valueOK := false
			if nodeIsTerm(cur) {
				if v, ok := nodeValueStrDirect(cur); ok {
					value = v
					valueOK = true
				}
			}
			// In a leaf-list, this annotation has the value of another entry.
			var oldValue string
			var old *C.struct_lyd_meta
			if op == RawDiffOpReplace && schema != nil && uint16(schema.nodetype) == C.LYS_LEAF {
				old = C.lyd_find_meta(cur.meta, yangMod, C.cam_cstr_orig_value())
			}
			if old != nil {
				oldValue = C.GoString(C.cam_lyd_get_meta_value(old))
			}
			isUserOrdered := schema != nil && isUserOrderedSchema(uint16(schema.nodetype), uint32(schema.flags))
			*out = append(*out, RawDiffEdit{
				Op:            op,
				Path:          path,
				Value:         value,
				ValueOK:       valueOK,
				OldValue:      oldValue,
				OldValueOK:    old != nil,
				IsUserOrdered: isUserOrdered,
			})
		}
		if child := C.cam_lyd_child(cur); child != nil {
			if err := d.collectEdits(child, yangMod, out); err != nil {
				return err
			}
		}
		cur = cur.next
		if cur == node {
			break
		}
	}
	return nil
}

func (d *RawDataDiff) inheritedOp(node *C.struct_lyd_node, yangMod *C.struct_lys_module) (RawDiffOp, error) {
	for cur := node; cur != nil; cur = cur.parent {
		meta := C.lyd_find_meta(cur.meta, yangMod, C.cam_cstr_operation())
		if meta != nil {
			val, err := d.metaValueStr(meta)
			if err != nil {
				return RawDiffOpNone, err
			}
			switch val {
			case "create":
				return RawDiffOpCreate, nil
			case "delete":
				return RawDiffOpDelete, nil
			case "replace":
				return RawDiffOpReplace, nil
			case "none":
				return RawDiffOpNone, nil
			default:
				return RawDiffOpNone, nil
			}
		}
	}
	return RawDiffOpNone, nil
}

func (d *RawDataDiff) metaValueStr(meta *C.struct_lyd_meta) (string, error) {
	if meta == nil {
		return "", nil
	}
	value := C.cam_lyd_get_meta_value(meta)
	if value != nil {
		return C.GoString(value), nil
	}
	return "", nil
}

// nodeValueStrDirect reads the canonical value string through libyang's public
// value accessor. It returns ("", false) for non-term nodes or missing values.
func nodeValueStrDirect(node *C.struct_lyd_node) (string, bool) {
	if !nodeIsTerm(node) {
		return "", false
	}
	value := C.cam_lyd_get_value(node)
	if value == nil {
		return "", false
	}
	return C.GoString(value), true
}

// RawUserOrderedList is a positional-only handle to an `ordered-by user` list.
// It maps 1:1 to libyang's caller-authoritative insert functions. There is no
// order-agnostic mutator. It keeps its owning RawDataTree alive.
type RawUserOrderedList struct {
	owner *RawDataTree
	// Any entry of the list. A handle is only valid until another change of the
	// tree. The siblings are found from here, because a list at the top level has
	// no parent.
	entry *C.struct_lyd_node
}

// take takes the entry out of its tree. It refuses an entry that is not of this
// list before that, so the entry stays usable. Schema nodes belong to one
// context, so an entry from another context is refused too. AddDefaults on the
// entry adds implicit nodes at the top level beside it, which can be of the same
// leaf-list. They are freed, but not if they have metadata.
func (l *RawUserOrderedList) take(entry *RawDataTree) (*C.struct_lyd_node, error) {
	err := entry.requireContext()
	if err != nil {
		return nil, err
	}
	if entry == l.owner {
		return nil, errors.New("entry is the tree of this list")
	}
	var explicit, implicit []*C.struct_lyd_node
	for cur := C.lyd_first_sibling(entry.tree); cur != nil; cur = cur.next {
		switch {
		case cur.schema == nil || cur.flags&C.LYD_DEFAULT == 0 || C.cam_any_metadata(cur) != 0:
			explicit = append(explicit, cur)
		case cur.schema == l.entry.schema:
			implicit = append(implicit, cur)
		}
	}
	entries := explicit
	if len(explicit) == 0 {
		entries = implicit
	}
	if len(entries) != 1 || entries[0].schema != l.entry.schema {
		return nil, errors.New("entry is not one entry of this list")
	}
	node := entries[0]
	if uint16(node.schema.nodetype) == C.LYS_LEAFLIST && C.cam_node_has_printable_meta(node) != 0 &&
		C.cam_find_opaq_meta_sibling(C.lyd_first_sibling(l.entry), l.entry) != nil {
		return nil, errors.New("conflicting JSON metadata member on target leaf-list")
	}
	if C.cam_tree_in_anyxml(C.cam_lyd_parent(l.entry)) != 0 && C.cam_anyxml_has_dup_inst(l.entry, node) != 0 {
		return nil, errors.New("duplicate instance in anyxml list")
	}
	reenteringAnyXML := C.cam_tree_in_anyxml(C.cam_lyd_parent(l.entry)) != 0 && C.cam_tree_in_anyxml(C.cam_lyd_parent(node)) == 0
	if reenteringAnyXML && C.cam_check_insert_into_anyxml(node) != C.LY_SUCCESS {
		return nil, errors.New("conflicting JSON member names in anyxml list entry")
	}
	if reenteringAnyXML {
		C.cam_canonicalize_into_anyxml(node)
	}
	C.cam_mark_tree(node, 1)
	entry.intoRaw()
	if rest := node.prev; rest != node {
		C.lyd_unlink_tree(node)
		C.lyd_free_siblings(rest)
	}
	return node, nil
}

// added completes an insert. A given entry replaces the defaults of its leaf-list
// (RFC 7950 section 7.7.2), while an unused implicit default entry is dropped.
func (l *RawUserOrderedList) added(node *C.struct_lyd_node) {
	if l.owner.tree != nil {
		l.owner.tree = C.lyd_first_sibling(l.owner.tree)
	}
	if node.flags&C.LYD_DEFAULT != 0 && C.cam_stays(node, 0) == 0 && C.cam_any_metadata(node) == 0 &&
		C.cam_default_unused(C.lyd_first_sibling(node), C.cam_lyd_parent(node), node.schema) != 0 {
		l.owner.reanchorBeforeDetach(node)
		C.lyd_free_tree(node)
		l.owner.changed()
		return
	}
	if node.flags&C.LYD_DEFAULT == 0 {
		l.entry = node
		l.owner.removeReplaced(node)
		_ = C.cam_promote_anyxml_meta(node)
	}
	if l.owner.tree != nil {
		l.owner.tree = C.lyd_first_sibling(l.owner.tree)
		C.cam_drop_false_defaults(&l.owner.tree) //nolint:gocritic // dupSubExpr false positive on cgo-rewritten call
	}
	l.owner.changed()
}

// InsertFirst inserts entry as the first sibling.
func (l *RawUserOrderedList) InsertFirst(entry *RawDataTree) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(l.owner)
	// Insert before the first entry OF THIS LIST, not the parent's first child
	// (which may be a foreign sibling).
	return insertBeforeNode(l, l.nth(0), entry)
}

// InsertLast inserts entry as the last entry of the list.
func (l *RawUserOrderedList) InsertLast(entry *RawDataTree) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(l.owner)
	node, err := l.take(entry)
	if err != nil {
		return err
	}
	if rc := C.lyd_insert_sibling(l.entry, node, nil); rc != C.LY_SUCCESS {
		C.lyd_free_tree(node)
		return fmt.Errorf("lyd_insert_sibling failed: rc=%d", int(rc))
	}
	l.added(node)
	return nil
}

// InsertBefore inserts entry before the entry at index.
func (l *RawUserOrderedList) InsertBefore(index int, entry *RawDataTree) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(l.owner)
	sib := l.nth(index)
	if sib == nil {
		return fmt.Errorf("insert_before index %d out of range", index)
	}
	return insertBeforeNode(l, sib, entry)
}

// InsertAfter inserts entry after the entry at index.
func (l *RawUserOrderedList) InsertAfter(index int, entry *RawDataTree) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(l.owner)
	sib := l.nth(index)
	if sib == nil {
		return fmt.Errorf("insert_after index %d out of range", index)
	}
	node, err := l.take(entry)
	if err != nil {
		return err
	}
	if rc := C.lyd_insert_after(sib, node); rc != C.LY_SUCCESS {
		C.lyd_free_tree(node)
		return fmt.Errorf("lyd_insert_after failed: rc=%d", int(rc))
	}
	l.added(node)
	return nil
}

// MoveBefore moves the entry at `what` before the entry at `point`.
func (l *RawUserOrderedList) MoveBefore(what, point int) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(l.owner)
	w, p := l.nth(what), l.nth(point)
	if w == nil || p == nil {
		return fmt.Errorf("move_before index out of range")
	}
	if rc := C.lyd_insert_before(p, w); rc != C.LY_SUCCESS {
		return fmt.Errorf("lyd_insert_before (move) failed: rc=%d", int(rc))
	}
	l.owner.changed()
	return nil
}

// MoveAfter moves the entry at `what` after the entry at `point`.
func (l *RawUserOrderedList) MoveAfter(what, point int) error {
	defer pinToOSThread()()
	defer runtime.KeepAlive(l.owner)
	w, p := l.nth(what), l.nth(point)
	if w == nil || p == nil {
		return fmt.Errorf("move_after index out of range")
	}
	if rc := C.lyd_insert_after(p, w); rc != C.LY_SUCCESS {
		return fmt.Errorf("lyd_insert_after (move) failed: rc=%d", int(rc))
	}
	l.owner.changed()
	return nil
}

func (l *RawUserOrderedList) nth(n int) *C.struct_lyd_node {
	defer runtime.KeepAlive(l.owner)
	// Index relative to THIS list's entries only. A parent container may hold
	// other siblings (other lists, also with the same name from another module,
	// and leaves), so filter by schema node per the adapter contract's filtered
	// positional traversal. Without this, an index
	// walks across foreign siblings and inserts/moves relative to the wrong node,
	// silently corrupting the structural order this project exists to protect.
	i := 0
	for child := C.lyd_first_sibling(l.entry); child != nil; child = child.next {
		if child.schema != l.entry.schema {
			continue
		}
		if i == n {
			return child
		}
		i++
	}
	return nil
}

func insertBeforeNode(l *RawUserOrderedList, sibling *C.struct_lyd_node, entry *RawDataTree) error {
	defer runtime.KeepAlive(l.owner)
	node, err := l.take(entry)
	if err != nil {
		return err
	}
	if rc := C.lyd_insert_before(sibling, node); rc != C.LY_SUCCESS {
		C.lyd_free_tree(node)
		return fmt.Errorf("lyd_insert_before failed: rc=%d", int(rc))
	}
	l.added(node)
	return nil
}
