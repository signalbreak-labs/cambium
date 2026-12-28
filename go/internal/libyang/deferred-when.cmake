# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 signalbreak-labs
#
# Only the private build copy of libyang 5.4.9 is edited. Review this
# workaround on any upstream change, including changes in queue ownership.
file(SHA256 "${SOURCE}" digest)
if(NOT digest STREQUAL "db002fd43c6af45042cb9310978fc0e0bb55c53bf3133e086b192eae8b4d450a")
    message(FATAL_ERROR "Review the libyang cross-module when workaround for this version")
endif()
file(READ "${SOURCE}" source)
function(replace_once before after)
    string(FIND "${source}" "${before}" first)
    string(FIND "${source}" "${before}" last REVERSE)
    if(first EQUAL -1 OR NOT first EQUAL last)
        message(FATAL_ERROR "Unexpected libyang validation source near ${before}")
    endif()
    string(REPLACE "${before}" "${after}" source "${source}")
    set(source "${source}" PARENT_SCOPE)
endfunction()
# Replace everything from one unique line up to, but not including, another.
function(replace_range first last after)
    string(FIND "${source}" "${first}" begin)
    string(FIND "${source}" "${last}" end)
    if(begin EQUAL -1 OR NOT end GREATER begin)
        message(FATAL_ERROR "Unexpected libyang source near ${first}")
    endif()
    math(EXPR length "${end} - ${begin}")
    string(SUBSTRING "${source}" ${begin} ${length} before)
    replace_once("${before}" "${after}")
    set(source "${source}" PARENT_SCOPE)
endfunction()

# Opaque children have no schema or typed value to remove from the queue.
replace_once("            if ((iter->schema->nodetype & LYD_NODE_TERM) &&"
             "            if (iter->schema && (iter->schema->nodetype & LYD_NODE_TERM) &&")

# A condition can depend on another one, also through the text of a union value,
# whose type can depend on whether another node exists. The pinned engine removes
# a node as soon as its condition is false, so a text that changes later removed
# the wrong nodes, which cannot be undone. Only hide such nodes, and repeat with
# the types that result until nothing changes. Then remove what is still hidden
# and report what is wrong in the final data.
#
# LYD_WHEN_TRUE is also the permission to remove a default or previously valid
# node. Save it in a private, unused node flag. The nodes stay in the queue, so
# that their conditions can be resolved again.
replace_once([=[
#include "tree_data_internal.h"
]=] [=[
#include "tree_data_internal.h"
#include "tree_data_sorted.h"
]=])
replace_range([=[
/**
 * @brief Evaluate when conditions of collected unres nodes.
]=] [=[
LY_ERR
lyd_validate_unres(struct lyd_node **tree, const struct lys_module *mod, enum lyd_type data_type,
]=] [=[
static LY_ERR lyd_validate_duplicates(const struct lyd_node *first, const struct lyd_node *node, uint32_t val_opts);

#define CAM_PREVIOUS_WHEN 0x10u  /**< the condition was true before, a node without it is not removed but wrong */
#define CAM_WAS_TRUE 0x40u       /**< the condition was true in the previous round */
#define CAM_ENDS_CASE 0x80u      /**< without this node its case has no given node */
#define CAM_ASSUMED_WHEN 0x200u  /**< not validated before, so do not remember the result */
#define CAM_MAX_PASSES 10        /**< for references between values, more follow with the next round */
#define CAM_VALIDATE_NEW_DEFAULTS 0x80000000u /**< only drop newly imported defaults with false conditions */
#define CAM_PRE_NODE 0x1000u     /**< newly imported default or ancestor during transfer check */
#define CAM_IMPORTED_DFLT 0x2000u /**< default node newly imported by Merge or UserOrderedList insert */
#define CAM_OPAQ_INPUT 0x00010000u    /**< opaque node created for RPC/action input */
#define CAM_OPAQ_OUTPUT 0x00020000u   /**< opaque node created for RPC/action output */
#define CAM_OPAQ_NULL 0x00040000u     /**< JSON opaque node parsed from literal null */
#define CAM_OPAQ_RAW_JSON 0x00080000u /**< JSON opaque node storing raw JSON array text */
#define CAM_OPAQ_HINTS_MASK 0x0000FFFFu

static void
cam_restore_when(void *ptr)
{
    struct lyd_node *node = ptr;

    if (node) {
        node->flags |= (node->flags & CAM_PREVIOUS_WHEN) ? LYD_WHEN_TRUE : 0;
        node->flags &= ~((node->flags & CAM_ASSUMED_WHEN) ? CAM_ASSUMED_WHEN | LYD_WHEN_TRUE : 0u);
        node->flags &= ~(CAM_PREVIOUS_WHEN | CAM_WHEN_FALSE | CAM_WAS_TRUE | CAM_ENDS_CASE);
    }
}

static const struct lysc_type *
cam_meta_type(const struct lyd_meta *meta)
{
    const struct lysc_type *type = NULL;

    lyplg_ext_get_storage(meta->annotation, LY_STMT_TYPE, sizeof type, (const void **)&type);
    return type;
}

/* Evaluate the conditions that are not decided. Without waiting for others, which
 * is LYXP_IGNORE_WHEN, evaluate all of them. If not to @p report it, a condition
 * that is false or fails can still become true and is one of the @p pending. */
static LY_ERR
lyd_validate_unres_when(const struct lyd_node *tree, struct ly_set *node_when, uint32_t val_opts, uint32_t xpath_options,
        ly_bool report, uint32_t *pending)
{
    LY_ERR r, rc = LY_SUCCESS;
    const struct lysc_when *disabled;
    const struct lyd_node *parent;
    struct lyd_node *node, *ended;
    uint32_t i;
    ly_bool wait;

    *pending = 0;
    for (i = node_when->count; i; --i) {
        node = node_when->dnodes[i - 1];
        if (!node || (!(xpath_options & LYXP_IGNORE_WHEN) && (node->flags & (LYD_WHEN_TRUE | CAM_WHEN_FALSE)))) {
            continue;
        }

        /* a removed ancestor removes even a newly supplied child, whatever its condition is */
        wait = 0;
        ended = NULL;
        for (parent = node->parent; parent && !(parent->flags & CAM_WHEN_FALSE); parent = parent->parent) {
            wait |= (parent->flags & (CAM_PREVIOUS_WHEN | LYD_WHEN_TRUE)) == CAM_PREVIOUS_WHEN;
            ended = (parent->flags & CAM_CASE_ENDED) ? (struct lyd_node *)parent : ended;
        }
        if (parent) {
            continue;
        } else if (wait) {
            ++(*pending);
            continue;
        }

        /* evaluate all when expressions that affect this node's existence */
        node->flags &= ~(LYD_WHEN_TRUE | CAM_WHEN_FALSE);
        if (ended) {
            /* it exists together with this node */
            ended->flags &= ~CAM_CASE_ENDED;
        }
        r = lyd_validate_node_when(tree, node, node->schema, xpath_options, &disabled);
        if (ended) {
            ended->flags |= CAM_CASE_ENDED;
        }
        if (r == LY_EINCOMPLETE) {
            ++(*pending);
        } else if (r && (r != LY_EMEM) && (xpath_options & LYXP_IGNORE_WHEN) && !(node->flags & LYD_DEFAULT)) {
            /* only the defaults are updated, and validation reports it */
            node->flags |= LYD_WHEN_TRUE;
        } else if (r && !report && (r != LY_EMEM)) {
            /* a function can fail for a text that is not the final one */
            ++(*pending);
        } else if (r) {
            /* error, printed once */
            node_when->objs[i - 1] = NULL;
            cam_restore_when(node);
            LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
        } else if (!disabled) {
            node->flags |= LYD_WHEN_TRUE;
        } else if (node->flags & CAM_PREVIOUS_WHEN) {
            node->flags |= CAM_WHEN_FALSE;
        } else if (!report) {
            ++(*pending);
        } else {
            node_when->objs[i - 1] = NULL;
            cam_restore_when(node);
            if (val_opts & LYD_VALIDATE_OPERATIONAL) {
                /* only a warning */
                LOGWRN(LYD_CTX(node), "When condition \"%s\" not satisfied.", disabled->cond->expr);
            } else {
                /* invalid data */
                LOGVAL(LYD_CTX(node), node, LY_VCODE_NOWHEN, disabled->cond->expr);
                r = LY_EVALID;
                LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
            }
        }
    }

cleanup:
    return rc;
}

/* Evaluate conditions as long as there is progress. */
static LY_ERR
cam_resolve_pending(const struct lyd_node *tree, struct ly_set *node_when, uint32_t val_opts, uint32_t xpath_options,
        ly_bool report, uint32_t *pending)
{
    LY_ERR r, rc = LY_SUCCESS;
    uint32_t before, *prev_lo = NULL, temp_lo = 0;

    if (!report) {
        prev_lo = ly_temp_log_options(&temp_lo);
    }
    *pending = UINT32_MAX;
    do {
        before = *pending;
        r = lyd_validate_unres_when(tree, node_when, val_opts, xpath_options, report, pending);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
    } while (*pending && (*pending < before));

cleanup:
    if (!report) {
        ly_temp_log_options(prev_lo);
    }
    return rc;
}

/* The values that can change with the nodes that exist, and what is known of them. */
struct cam_values {
    const struct ly_set *nodes;
    const struct ly_set *meta;
    uint64_t hidden;         /* which nodes were hidden for the last update */
    ly_bool known;           /* there was an update */
    ly_bool settled;         /* the last pass has changed nothing */
    uint32_t failed[2];      /* how many are not valid, the ones that depend on other values are counted apart */
};

/* Whether the value that a type gives depends on the text of other values. */
static ly_bool
cam_reads_values(const struct lysc_type *type)
{
    const struct lysc_type_leafref *type_l = (const struct lysc_type_leafref *)type;
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    LY_ARRAY_COUNT_TYPE u;

    if (type->basetype == LY_TYPE_UNION) {
        LY_ARRAY_FOR(type_u->types, u) {
            LY_CHECK_RET(cam_reads_values(type_u->types[u]), 1);
        }
        return 0;
    } else if (type->basetype == LY_TYPE_LEAFREF) {
        return type_l->realtype && (cam_can_change(type_l->realtype) || strchr(type_l->path->expr, '['));
    }
    /* a path can have keys */
    return (type->basetype == LY_TYPE_INST) && cam_needs_instance(type);
}

/* Add the text of a value and its types to a hash. */
static uint64_t
cam_add_value(uint64_t state, const struct ly_ctx *ctx, const struct lyd_value *value)
{
    const uint64_t prime = 1099511628211u;
    const char *text = lyd_value_get_canonical(ctx, value);

    for ( ; text && *text; ++text) {
        state = (state + (unsigned char)*text + 1) * prime;
    }
    for ( ; value->realtype->basetype == LY_TYPE_UNION; value = &value->subvalue->value) {}
    return (state + (uintptr_t)value->realtype) * prime;
}

/* The hash of a list entry and its place in the tree that sorts the entries depend on
 * the changed value. Without this tree the next new entry creates it again. The entry
 * can be a duplicate now, which is checked like that of a new node. */
static void
cam_entry_changed(struct lyd_node *node)
{
    struct lyd_node *leader;

    if (lysc_is_key(node->schema)) {
        node = node->parent;
    }
    if (!node || !node->schema || !(node->schema->nodetype & (LYS_LIST | LYS_LEAFLIST))) {
        return;
    }
    lyd_unlink_hash(node);
    lyd_hash(node);
    lyd_insert_hash(node);
    if (lyds_is_supported(node) && !lyd_find_sibling_schema(node, node->schema, &leader)) {
        lyds_free_metadata(leader);
    }
    node->flags |= LYD_NEW;
}

/* Validate a value, which can give it another type. */
static LY_ERR
cam_validate_value(const struct lysc_type *type, struct lyd_value *value, struct lyd_node *node, ly_bool is_meta,
        const struct lyd_node *tree, ly_bool *changed)
{
    const struct ly_ctx *ctx = LYD_CTX(node);
    ly_bool can_change = cam_can_change(type);
    uint64_t before = can_change ? cam_add_value(0, ctx, value) : 0;
    LY_ERR rc;

    rc = lyd_value_validate_incomplete(ctx, type, value, node, tree);
    if (can_change && (cam_add_value(0, ctx, value) != before)) {
        *changed = 1;
        if (!is_meta) {
            cam_entry_changed(node);
        }
    }
    return rc;
}

/* Whether validation can change the value of a leaf-list entry, or of a key. */
static ly_bool
cam_entry_can_change(const struct lyd_node *entry)
{
    const struct lyd_node *key;

    if (entry->schema->nodetype == LYS_LEAFLIST) {
        return cam_can_change(((const struct lysc_node_leaflist *)entry->schema)->type);
    } else if (entry->schema->nodetype == LYS_LIST) {
        for (key = lyd_child(entry); key && key->schema && lysc_is_key(key->schema); key = key->next) {
            LY_CHECK_RET(cam_can_change(((const struct lysc_node_leaf *)key->schema)->type), 1);
        }
    }
    return 0;
}

/* Move an entry whose value has changed to its place in a sorted list. */
static LY_ERR
cam_sort_entry(struct lyd_node **tree, struct lyd_node *entry)
{
    struct lyd_node *first, *leader;

    if (!lyds_is_supported(entry) ||
            ((!entry->prev->next || (entry->prev->schema != entry->schema) || (lyds_compare_single(entry->prev, entry) <= 0)) &&
            (!entry->next || (entry->next->schema != entry->schema) || (lyds_compare_single(entry, entry->next) <= 0)))) {
        return LY_SUCCESS;
    }

    /* the first insertion sorts all entries, because it creates their sorting tree again */
    first = lyd_first_sibling(entry);
    LY_CHECK_RET(lyd_find_sibling_schema(first, entry->schema, &leader));
    leader = (leader == entry) ? entry->next : leader;
    lyd_unlink_ignore_lyds(&first, entry);
    LY_CHECK_RET(lyds_insert(&first, &leader, entry));
    lyd_insert_hash(entry);
    if (*tree && ((*tree)->parent == entry->parent)) {
        *tree = first;
    }
    return LY_SUCCESS;
}

/* Give the values the types that they have in the current data, without the hidden
 * nodes, and sort the entries of lists by them. A value that is not valid keeps its
 * type. If the same nodes exist as before, only values that depend on others can still
 * change. */
static LY_ERR
cam_update_values(struct lyd_node **tree, struct cam_values *values, uint64_t hidden)
{
    struct lyd_node *node;
    struct lyd_meta *meta;
    const struct lysc_type *type;
    uint32_t i, pass, *prev_lo, temp_lo = 0, nodes = values->nodes ? values->nodes->count : 0;
    uint32_t count = nodes + (values->meta ? values->meta->count : 0);
    ly_bool all = !values->known || (values->hidden != hidden), changed = 1, any = 0, reads;
    LY_ERR r, rc = LY_SUCCESS;

    if (!all && values->settled) {
        return LY_SUCCESS;
    }
    values->hidden = hidden;
    values->known = 1;

    prev_lo = ly_temp_log_options(&temp_lo);
    for (pass = 0; changed && (pass < CAM_MAX_PASSES); ++pass, all = 0) {
        changed = 0;
        values->failed[0] = all ? 0 : values->failed[0];
        values->failed[1] = 0;
        for (i = 0; i < count; ++i) {
            meta = (i < nodes) ? NULL : values->meta->objs[i - nodes];
            node = meta ? meta->parent : values->nodes->dnodes[i];
            type = meta ? cam_meta_type(meta) : ((struct lysc_node_leaf *)node->schema)->type;
            if (!cam_can_change(type)) {
                continue;
            }
            reads = cam_reads_values(type);
            if ((!all && !reads) || cam_is_hidden(node)) {
                continue;
            }
            r = cam_validate_value(type, meta ? &meta->value : &((struct lyd_node_term *)node)->value, node, meta ? 1 : 0,
                    *tree, &changed);
            LY_CHECK_ERR_GOTO(r == LY_EMEM, rc = r, cleanup);
            values->failed[reads] += r ? 1 : 0;
        }
        any |= changed;
    }
    values->settled = !changed;

    /* conditions can use the position of an entry */
    for (i = 0; any && (i < nodes); ++i) {
        node = values->nodes->dnodes[i];
        node = lysc_is_key(node->schema) ? node->parent : node;
        if (node && (node->flags & LYD_NEW) && cam_entry_can_change(node)) {
            LY_CHECK_GOTO(rc = cam_sort_entry(tree, node), cleanup);
        }
    }

cleanup:
    ly_temp_log_options(prev_lo);
    return rc;
}

/* Check an entry whose value has changed for duplicates, and sort it. */
static LY_ERR
cam_finish_entry(struct lyd_node **tree, struct lyd_node *node, uint32_t val_opts)
{
    LY_ERR rc;

    node = lysc_is_key(node->schema) ? node->parent : node;
    if (!node || !(node->flags & LYD_NEW) || !(node->schema->nodetype & (LYS_LIST | LYS_LEAFLIST))) {
        return LY_SUCCESS;
    }
    LY_CHECK_RET(cam_sort_entry(tree, node));
    rc = lyd_validate_duplicates(lyd_first_sibling(node), node, val_opts);
    node->flags &= ~LYD_NEW;
    node->flags |= rc ? CAM_DUPLICATE : 0;
    return rc;
}

/* Check the new entries, and those whose value has changed. Then only the values that
 * are not known to be valid are left in the queues. */
static LY_ERR
cam_finish_values(struct lyd_node **tree, struct cam_values *values, struct ly_set *node_types,
        struct ly_set *meta_types, uint32_t val_opts)
{
    LY_ERR r, rc = LY_SUCCESS;
    struct lyd_node *node;
    uint32_t i, used;

    for (i = 0; node_types && (i < node_types->count); ++i) {
        node = node_types->dnodes[i];
        if (!cam_can_change(((struct lysc_node_leaf *)node->schema)->type)) {
            continue;
        }
        r = cam_finish_entry(tree, node, val_opts);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
    }

    if (!values->settled || values->failed[0] || values->failed[1]) {
        goto cleanup;
    }
    for (i = used = 0; node_types && (i < node_types->count); ++i) {
        if (!cam_can_change(((struct lysc_node_leaf *)node_types->dnodes[i]->schema)->type)) {
            node_types->objs[used++] = node_types->objs[i];
        }
    }
    if (node_types) {
        node_types->count = used;
    }
    for (i = used = 0; meta_types && (i < meta_types->count); ++i) {
        if (!cam_can_change(cam_meta_type(meta_types->objs[i]))) {
            meta_types->objs[used++] = meta_types->objs[i];
        }
    }
    if (meta_types) {
        meta_types->count = used;
    }

cleanup:
    return rc;
}

/* What the next round depends on: the values that can change and, if conditions do
 * not wait for each other, which nodes are hidden. */
static uint64_t
cam_when_state(const struct ly_set *node_when, const struct ly_set *node_types, const struct ly_set *meta_types)
{
    const uint64_t prime = 1099511628211u;
    uint64_t state = 0;
    const struct lyd_node_term *node;
    const struct lyd_meta *meta;
    uint32_t i;

    for (i = 0; node_when && (i < node_when->count); ++i) {
        state = (state + ((node_when->objs[i] && (node_when->dnodes[i]->flags & CAM_WHEN_FALSE)) ? 2 : 1)) * prime;
    }
    for (i = 0; node_types && (i < node_types->count); ++i) {
        node = node_types->objs[i];
        if (cam_can_change(((struct lysc_node_leaf *)node->schema)->type)) {
            state = cam_add_value(state, LYD_CTX(node), &node->value);
        }
    }
    for (i = 0; meta_types && (i < meta_types->count); ++i) {
        meta = meta_types->objs[i];
        if (cam_can_change(cam_meta_type(meta))) {
            state = cam_add_value(state, LYD_CTX(meta->parent), &meta->value);
        }
    }
    return state;
}

/* Whether there is given data in a node, which is not hidden. */
static ly_bool
cam_is_given(const struct lyd_node *node)
{
    const struct lyd_node *child;

    if (node->flags & (LYD_DEFAULT | CAM_WHEN_FALSE)) {
        return 0;
    } else if (!node->schema || (node->schema->nodetype != LYS_CONTAINER) || (node->schema->flags & LYS_PRESENCE)) {
        return 1;
    }
    LY_LIST_FOR(lyd_child(node), child) {
        LY_CHECK_RET(cam_is_given(child), 1);
    }
    return 0;
}

/* The schema node that an opaque sibling names, if it is in a choice or case but not in
 * the case except. */
const struct lysc_node *
cam_opaque_case(const struct lyd_node *siblings, const struct lysc_node *in, const struct lysc_node *except)
{
    const struct lyd_node *node, *first = lyd_first_sibling(siblings);
    const struct lysc_node *schema, *parent;

    for (node = first ? first->prev : NULL; node && !node->schema; node = (node == first) ? NULL : node->prev) {
        schema = NULL;
        while ((schema = lys_getnext(schema, in, NULL, 0))) {
            if (!cam_opaq_matches_schema(node, schema)) {
                continue;
            }
            for (parent = schema->parent; (parent != in) && (parent != except); parent = parent->parent) {}
            LY_CHECK_RET(parent != except, schema);
        }
    }
    return NULL;
}

/* Whether a node of this schema is in a case that none of the given siblings
 * belongs to. The default case of a choice needs none, but the one around it does. */
static ly_bool
cam_case_ended(const struct lysc_node *schema, const struct lyd_node *siblings)
{
    const struct lyd_node *iter = NULL;
    const struct lysc_node *scase, *last = NULL;
    const struct lysc_node_choice *choice;

    for (scase = schema->parent; scase && (scase->nodetype == LYS_CASE); scase = choice->parent) {
        choice = (const struct lysc_node_choice *)scase->parent;
        if (!choice->dflt || (&choice->dflt->node != scase)) {
            do {
                iter = lys_getnext_data(iter, siblings, &last, scase, NULL);
            } while (iter && !cam_is_given(iter));
            return (iter || cam_opaque_case(siblings, scase, NULL)) ? 0 : 1;
        }
    }
    return 0;
}

/* Whether a node was given, but is hidden or a container that has only such nodes. */
ly_bool
cam_is_gone(const struct lyd_node *node)
{
    return !(node->flags & LYD_DEFAULT) && !cam_is_given(node);
}

/* If cases end with a hidden node, get this node or the container around it that is in
 * the outermost of these cases. */
static struct lyd_node *
cam_ends_case(struct lyd_node *node, const struct lyd_node *tree)
{
    struct lyd_node *top = NULL;

    do {
        if (cam_case_ended(node->schema, node->parent ? lyd_child(node->parent) : tree)) {
            top = node;
        }
        node = node->parent;
    } while (node && !cam_is_given(node));
    return top;
}

/* The cases that end during a validation. A condition can depend on the defaults of
 * another case and become true again. So add the defaults first, and remove the given
 * nodes that ended their cases only when no other case ends. */
struct cam_cases {
    struct ly_set hidden;    /* given nodes that stay hidden for the next pass */
    struct ly_set ended;     /* containers that are hidden because of them */
    uint64_t saved;          /* the cases that had ended in an earlier pass */
    uint32_t pass;
    uint32_t save;           /* the next pass to be saved */
    ly_bool again;           /* the defaults have to be added again */
    ly_bool repeats;         /* the cases depend on each other in a circle */
};

/* Find the cases that have ended, or are there again, since the defaults were added. */
static ly_bool
cam_cases_change(struct lyd_node *tree, const struct ly_set *node_when, struct cam_cases *cases)
{
    struct lyd_node *node;
    uint64_t state = 0;
    uint32_t i;
    ly_bool ends, changed = 0;

    for (i = 0; i < node_when->count; ++i) {
        node = node_when->dnodes[i];
        if (!node || (node->flags & LYD_DEFAULT)) {
            continue;
        }
        ends = (node->flags & CAM_WHEN_FALSE) && !cam_is_hidden(node->parent) && cam_ends_case(node, tree);
        state += ends ? ((uintptr_t)node >> 4) * 1099511628211u : 0;
        if (ends == !!(node->flags & CAM_ENDS_CASE)) {
            continue;
        }
        changed = 1;
        node->flags ^= CAM_ENDS_CASE;
        if (!ends) {
            /* it replaces the default case like new data */
            do {
                node->flags |= LYD_NEW;
                node = node->parent;
            } while (node && node->schema && (node->schema->nodetype == LYS_CONTAINER));
        }
    }

    if (changed && (state == cases->saved)) {
        cases->repeats = 1;
    } else if (changed && (++cases->pass == cases->save)) {
        cases->saved = state;
        cases->save *= 2;
    }
    return changed;
}

/* Whether a non-presence container whose own condition is not false has metadata,
 * or contains such a container. */
static ly_bool
cam_has_kept_meta(const struct lyd_node *node)
{
    const struct lyd_node *child;

    if (!node || !node->schema || !lysc_is_np_cont(node->schema) || (node->flags & CAM_WHEN_FALSE)) {
        return 0;
    }
    if (cam_node_has_printable_meta(node)) {
        return 1;
    }
    LY_LIST_FOR(lyd_child(node), child) {
        if (cam_has_kept_meta(child)) {
            return 1;
        }
    }
    return 0;
}

/* Highest ancestor container of @p node at or below @p top that has no kept metadata. */
static struct lyd_node *
cam_del_case_top(struct lyd_node *node, struct lyd_node *top)
{
    struct lyd_node *del = NULL, *cur;

    if (!top || (top == node)) {
        return NULL;
    }
    for (cur = node->parent; cur; cur = (cur == top) ? NULL : cur->parent) {
        if (!cam_has_kept_meta(cur)) {
            del = cur;
        }
    }
    return del;
}

/* Keep the given nodes hidden for the next pass. A node that validation has not
 * accepted before is still a new one. */
static LY_ERR
cam_keep_hidden(const struct lyd_node *tree, struct ly_set *node_when, struct cam_cases *cases)
{
    struct lyd_node *node, *top;
    uint32_t i, flags;

    for (i = 0; i < node_when->count; ++i) {
        node = node_when->dnodes[i];
        top = (node && (node->flags & CAM_ENDS_CASE)) ? cam_ends_case(node, tree) : NULL;
        top = cam_del_case_top(node, top);
        if (top && !(top->flags & CAM_CASE_ENDED)) {
            LY_CHECK_RET(ly_set_add(&cases->ended, top, 1, NULL));
            top->flags |= CAM_CASE_ENDED;
        }
    }
    for (i = 0; i < node_when->count; ++i) {
        if (!(node = node_when->dnodes[i])) {
            continue;
        }
        flags = (node->flags & LYD_DEFAULT) ? 0 : node->flags & (CAM_WHEN_FALSE | CAM_ENDS_CASE);
        node->flags &= ~LYD_WHEN_TRUE;
        cam_restore_when(node);
        if (flags) {
            LY_CHECK_RET(ly_set_add(&cases->hidden, node, 1, NULL));
            node->flags |= flags;
        }
    }
    ly_set_clean(node_when, NULL);
    return LY_SUCCESS;
}

static void
cam_show_hidden(void *node)
{
    ((struct lyd_node *)node)->flags &= ~(CAM_WHEN_FALSE | CAM_ENDS_CASE);
}

static void
cam_show_ended(void *node)
{
    ((struct lyd_node *)node)->flags &= ~CAM_CASE_ENDED;
}

static void cam_remove_defaults(struct lyd_node *parent, ly_bool keep_state, ly_bool only_new, struct lyd_node **diff);

/* Remove the hidden nodes, and what is below them from the queues before. If only defaults
 * are updated, given nodes and containers that have to stay do so, without their defaults. */
static LY_ERR
cam_remove_hidden(struct lyd_node **tree, const struct lys_module *mod, struct ly_set *node_when,
        struct ly_set *node_types, struct ly_set *meta_types, ly_bool only_defaults, ly_bool keep_state,
        ly_bool only_new, struct lyd_node **diff)
{
    struct lyd_node *node, *top, *del_top;
    struct ly_set kept_tops = {0};
    uint32_t i, used, count = node_when->count;
    LY_ERR rc = LY_SUCCESS;

    for (i = 0; !rc && (i < count); ++i) {
        node = node_when->dnodes[i];
        top = (node && (node->flags & CAM_ENDS_CASE)) ? cam_ends_case(node, *tree) : NULL;
        if (!top || (top == node)) {
            continue;
        }
        del_top = only_defaults ? top : cam_del_case_top(node, top);
        if (!only_defaults && (del_top != top)) {
            rc = ly_set_add(&kept_tops, top, 0, NULL);
        }
        if (!rc && del_top && !(del_top->flags & CAM_WHEN_FALSE)) {
            /* the container ends with the last given node in it, with a condition it is in the queue */
            del_top->flags |= CAM_WHEN_FALSE;
            rc = lysc_has_when(del_top->schema) ? LY_SUCCESS : ly_set_add(node_when, del_top, 1, NULL);
        }
    }
    for (i = used = 0; node_types && (i < node_types->count); ++i) {
        if (!cam_is_hidden(node_types->dnodes[i])) {
            node_types->objs[used++] = node_types->objs[i];
        }
    }
    if (node_types) {
        node_types->count = used;
    }
    for (i = used = 0; meta_types && (i < meta_types->count); ++i) {
        if (!cam_is_hidden(((struct lyd_meta *)meta_types->objs[i])->parent)) {
            meta_types->objs[used++] = meta_types->objs[i];
        }
    }
    if (meta_types) {
        meta_types->count = used;
    }
    for (i = 0; i < node_when->count; ++i) {
        node = node_when->dnodes[i];
        if (node && cam_is_hidden(node->parent)) {
            node_when->objs[i] = NULL;
            cam_restore_when(node);
        }
    }
    for (i = node_when->count; i; --i) {
        node = node_when->dnodes[i - 1];
        if (!node || !(node->flags & CAM_WHEN_FALSE)) {
            continue;
        }
        node_when->objs[i - 1] = NULL;
        cam_restore_when(node);
        if (only_defaults && (cam_stays(node, keep_state) || (only_new && !(node->flags & LYD_NEW)))) {
            cam_remove_defaults(node, keep_state, only_new, diff);
            continue;
        }
        lyd_validate_autodel_node_del(tree, node, mod, 1, NULL, NULL, NULL, diff);
    }
    for (i = 0; i < kept_tops.count; ++i) {
        cam_remove_defaults(kept_tops.dnodes[i], keep_state, 0, diff);
    }
    ly_set_erase(&kept_tops, NULL);
    return rc;
}

/* Resolve all conditions. If the data has @p failed before, do not report the
 * ones that depend on each other in a circle, which the schema compiler does not
 * always find. If @p cases of choices end with this, the nodes are only hidden, because
 * conditions can depend on the default cases, which the next pass adds. */
static LY_ERR
cam_resolve_when(struct lyd_node **tree, const struct lys_module *mod, struct ly_set *node_when, uint32_t when_xp_opts,
        struct ly_set *node_types, struct ly_set *meta_types, uint32_t val_opts, ly_bool failed, struct lyd_node **diff,
        struct cam_cases *cases)
{
    LY_ERR r, rc = LY_SUCCESS;
    const struct ly_set *hidden = (when_xp_opts & LYXP_IGNORE_WHEN) ? node_when : NULL;
    const struct lyd_node *unresolved;
    struct lyd_node *node;
    struct cam_values values = {.nodes = node_types, .meta = meta_types};
    uint64_t state, before, saved;
    uint32_t i, pending, round = 0, save = 1;
    ly_bool keep_state = (val_opts & LYD_VALIDATE_NO_STATE) ? 1 : 0;
    ly_bool only_new = (val_opts & CAM_VALIDATE_NEW_DEFAULTS) ? 1 : 0;

    if (cases) {
        /* after an error they need not be in the queue */
        ly_set_clean(&cases->hidden, failed ? cam_show_hidden : NULL);
        cases->again = 0;
    }
    for (i = 0; i < node_when->count; ++i) {
        node = node_when->dnodes[i];
        node->flags |= ((node->flags & LYD_WHEN_TRUE) || !cam_stays(node, 0)) ? CAM_PREVIOUS_WHEN : 0;
    }

    unresolved = NULL;
    state = saved = cam_when_state(hidden, node_types, meta_types);
    while (1) {
        before = state;
        for (i = 0; i < node_when->count; ++i) {
            if ((node = node_when->dnodes[i])) {
                node->flags &= ~CAM_WAS_TRUE;
                node->flags |= (node->flags & LYD_WHEN_TRUE) ? CAM_WAS_TRUE : 0;
                node->flags &= hidden ? ~0u : ~(LYD_WHEN_TRUE | CAM_WHEN_FALSE);
            }
        }
        /* conditions first, a value of a node that will be removed is of no interest */
        r = cam_resolve_pending(*tree, node_when, val_opts, when_xp_opts, 0, &pending);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
        r = cam_update_values(tree, &values, cam_when_state(node_when, NULL, NULL));
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);

        state = cam_when_state(hidden, node_types, meta_types);
        if (state == before) {
            unresolved = NULL;
            break;
        }
        for (i = 0; i < node_when->count; ++i) {
            node = node_when->dnodes[i];
            if (node && (!(node->flags & LYD_WHEN_TRUE) != !(node->flags & CAM_WAS_TRUE))) {
                unresolved = node;
            }
        }
        if (state == saved) {
            /* it repeats forever, which matters only if a condition changes on the way */
            break;
        }
        if (++round == save) {
            /* compare with later states, less and less often to find a circle of any length */
            saved = state;
            save *= 2;
            unresolved = NULL;
        }
    }

    if (!unresolved || failed || rc || (val_opts & LYD_VALIDATE_OPERATIONAL)) {
        unresolved = NULL;
        if (cases) {
            ly_set_clean(&cases->ended, cam_show_ended);
        }
        if (cases && !rc && !failed && cam_cases_change(*tree, node_when, cases)) {
            cases->again = 1;
            if (cases->repeats) {
                LY_CHECK_GOTO(rc = cam_remove_hidden(tree, mod, node_when, node_types, meta_types, hidden ? 1 : 0,
                        keep_state, only_new, diff), cleanup);
            }
            LY_CHECK_GOTO(rc = cam_keep_hidden(*tree, node_when, cases), cleanup);
            goto cleanup;
        }
        r = cam_remove_hidden(tree, mod, node_when, node_types, meta_types, hidden ? 1 : 0, keep_state, only_new, diff);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        if (pending) {
            r = cam_resolve_pending(*tree, node_when, val_opts, when_xp_opts, 1, &pending);
            LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
        }
        if (pending && !rc && !failed && !(val_opts & LYD_VALIDATE_OPERATIONAL)) {
            for (i = 0; !node_when->objs[i] || (node_when->dnodes[i]->flags & LYD_WHEN_TRUE); ++i) {}
            unresolved = node_when->dnodes[i];
        }
        r = cam_finish_values(tree, &values, node_types, meta_types, val_opts);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
    }
    if (unresolved) {
        LOGERR(LYD_CTX(unresolved), LY_EINCOMPLETE, "Unresolved when condition on %s.", unresolved->schema->name);
        rc = LY_EINCOMPLETE;
    }

cleanup:
    ly_set_clean(node_when, cam_restore_when);
    return rc;
}

]=])
replace_range([=[
        /* evaluate all when conditions */
]=] [=[
    }

    if (node_types && node_types->count) {
        /* finish incompletely validated terminal values (traverse from the end for efficient set removal) */
]=] [=[
        r = cam_resolve_when(tree, mod, node_when, when_xp_opts, node_types, meta_types, val_opts, rc ? 1 : 0, diff,
                NULL);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
]=])
replace_once([=[
            r = lyd_value_validate_incomplete(LYD_CTX(node), type, &node->value, &node->node, *tree);
]=] [=[
            changed = 0;
            r = cam_validate_value(type, &node->value, &node->node, 0, *tree, &changed);
            LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
            r = changed ? cam_finish_entry(tree, &node->node, val_opts) : LY_SUCCESS;
]=])
replace_once([=[
    LY_ERR r, rc = LY_SUCCESS;
    uint32_t i;

    if (ext_val && ext_val->count) {
]=] [=[
    LY_ERR r, rc = LY_SUCCESS;
    uint32_t i;
    ly_bool changed;

    if (ext_val && ext_val->count) {
]=])

# A hidden node or empty default container does not select its case. After a failed
# validation, new case-selecting data in one case removes all older cases (RFC 7950
# sections 7.5.1, 7.9, 8.2 and 8.3.1).
replace_once([=[
/**
 * @brief Validate multiple case data existence with possible autodelete.
]=] [=[
/* Whether there is data in a node that no validation has checked yet. */
static ly_bool
cam_has_new(const struct lyd_node *node)
{
    const struct lyd_node *child;

    LY_CHECK_RET(!cam_is_gone(node) && (!node->schema || (node->flags & LYD_NEW)) &&
            !(node->flags & CAM_CHECKED) && cam_stays(node, 0), 1);
    LY_LIST_FOR(lyd_child(node), child) {
        LY_CHECK_RET(cam_has_new(child), 1);
    }
    return 0;
}

/* Whether a node has new data that selects its case. */
static ly_bool
cam_selects_new(const struct lyd_node *node)
{
    const struct lyd_node *child;

    if (cam_is_gone(node) || (node->flags & LYD_DEFAULT)) {
        return 0;
    }
    if ((!node->schema || ((node->flags & LYD_NEW) && !lysc_is_np_cont(node->schema))) &&
            !(node->flags & CAM_CHECKED)) {
        return 1;
    }
    LY_LIST_FOR(lyd_child(node), child) {
        LY_CHECK_RET(cam_selects_new(child), 1);
    }
    return 0;
}

const struct lysc_node *cam_opaque_schema(const struct lyd_node *parent_trg, const struct lyd_node *src);

/* Whether an opaque node names a schema node in @p scase. */
static ly_bool
cam_opaque_in_case(const struct lyd_node *node, const struct lysc_node *scase)
{
    const struct lysc_node *snode;

    if (!node || node->schema) {
        return 0;
    }
    snode = cam_opaque_schema(node->parent, node);
    for (snode = snode ? snode->parent : NULL; snode && (snode->nodetype & (LYS_CASE | LYS_CHOICE));
            snode = snode->parent) {
        if (snode == scase) {
            return 1;
        }
    }
    return 0;
}

/**
 * @brief Validate multiple case data existence with possible autodelete.
]=])
replace_once([=[
    const struct lysc_node *scase, *iter, *old_case = NULL, *new_case = NULL;
    struct lyd_node *match, *to_del;
    ly_bool found;

    LY_LIST_FOR((struct lysc_node *)choic->cases, scase) {
        found = 0;
        iter = NULL;
        match = NULL;
        while ((match = lys_getnext_data(match, *first, &iter, scase, NULL))) {
            if (match->flags & LYD_NEW) {
                /* a new case data found, nothing more to look for */
                found = 2;
                break;
            } else {
                /* and old case data found */
                if (found == 0) {
                    found = 1;
                }
            }
        }

        if (found == 1) {
            /* there should not be 2 old cases */
            if (old_case) {
                /* old data from 2 cases */
                LOG_LOCSET(&choic->node);
                LOGVAL(choic->module->ctx, NULL, LY_VCODE_DUPCASE, old_case->name, scase->name);
                LOG_LOCBACK(1);
                return LY_EVALID;
            }

            /* remember an old existing case */
            old_case = scase;
        } else if (found == 2) {
            if (new_case) {
                /* new data from 2 cases */
                LOG_LOCSET(&choic->node);
                LOGVAL(choic->module->ctx, NULL, LY_VCODE_DUPCASE, new_case->name, scase->name);
                LOG_LOCBACK(1);
                return LY_EVALID;
            }

            /* remember a new existing case */
            new_case = scase;
        }
    }

    if (old_case && new_case) {
        /* auto-delete old case */
        iter = NULL;
        match = NULL;
        to_del = NULL;
        while ((match = lys_getnext_data(match, *first, &iter, old_case, NULL))) {
            lyd_del_move_root(first, to_del, mod);

            /* free previous node */
            lyd_free_tree(to_del);
            if (diff) {
                /* add into diff */
                LY_CHECK_RET(lyd_val_diff_add(match, LYD_DIFF_OP_DELETE, diff));
            }
            to_del = match;
        }
        lyd_del_move_root(first, to_del, mod);
        lyd_free_tree(to_del);
    }
]=] [=[
    const struct lysc_node *scase, *iter, *old_case = NULL, *old_case2 = NULL, *new_case = NULL;
    struct lyd_node *match, *to_del, *first_sib;
    ly_bool has_old, has_new, new_given = 0;

    LY_LIST_FOR((struct lysc_node *)choic->cases, scase) {
        has_old = 0;
        has_new = 0;
        iter = NULL;
        match = NULL;
        while ((match = lys_getnext_data(match, *first, &iter, scase, NULL))) {
            if (cam_is_gone(match) || ((match->flags & LYD_DEFAULT) && !cam_stays(match, 0))) {
                continue;
            }
            if (cam_has_new(match)) {
                has_new = 1;
                if (cam_selects_new(match)) {
                    new_given = 1;
                }
            } else {
                has_old = 1;
            }
        }
        first_sib = lyd_first_sibling(*first);
        for (match = first_sib ? first_sib->prev : NULL; match && !match->schema;
                match = (match == first_sib) ? NULL : match->prev) {
            if (!cam_opaque_in_case(match, scase)) {
                continue;
            }
            if (cam_has_new(match)) {
                has_new = 1;
                if (cam_selects_new(match)) {
                    new_given = 1;
                }
            } else {
                has_old = 1;
            }
        }

        if (has_new) {
            if (new_case) {
                /* new data from 2 cases */
                LOG_LOCSET(&choic->node);
                LOGVAL(choic->module->ctx, NULL, LY_VCODE_DUPCASE, new_case->name, scase->name);
                LOG_LOCBACK(1);
                return LY_EVALID;
            }

            /* remember a new existing case */
            new_case = scase;
        } else if (has_old) {
            if (!old_case) {
                old_case = scase;
            } else if (!old_case2) {
                old_case2 = scase;
            }
        }
    }

    if (old_case && new_case && !new_given) {
        LOG_LOCSET(&choic->node);
        LOGVAL(choic->module->ctx, NULL, LY_VCODE_DUPCASE, old_case->name, new_case->name);
        LOG_LOCBACK(1);
        return LY_EVALID;
    } else if (old_case2 && !new_case) {
        LOG_LOCSET(&choic->node);
        LOGVAL(choic->module->ctx, NULL, LY_VCODE_DUPCASE, old_case->name, old_case2->name);
        LOG_LOCBACK(1);
        return LY_EVALID;
    } else if (old_case && new_case) {
        /* auto-delete all older cases */
        LY_LIST_FOR((struct lysc_node *)choic->cases, scase) {
            if (scase == new_case) {
                continue;
            }
            iter = NULL;
            match = NULL;
            to_del = NULL;
            while ((match = lys_getnext_data(match, *first, &iter, scase, NULL))) {
                lyd_del_move_root(first, to_del, mod);

                /* free previous node */
                lyd_free_tree(to_del);
                if (diff) {
                    /* add into diff */
                    LY_CHECK_RET(lyd_val_diff_add(match, LYD_DIFF_OP_DELETE, diff));
                }
                to_del = match;
            }
            lyd_del_move_root(first, to_del, mod);
            lyd_free_tree(to_del);

            first_sib = lyd_first_sibling(*first);
            match = first_sib ? first_sib->prev : NULL;
            while (match && !match->schema) {
                to_del = match;
                match = (match == first_sib) ? NULL : match->prev;
                if (cam_opaque_in_case(to_del, scase)) {
                    if (to_del == first_sib) {
                        first_sib = to_del->next;
                    }
                    lyd_del_move_root(first, to_del, mod);
                    lyd_free_tree(to_del);
                }
            }
        }
    }
]=])
replace_once([=[
        /* some data of a choice case exist */
        if (lys_getnext_data(NULL, first, NULL, snode, NULL)) {
            return LY_SUCCESS;
        }
]=] [=[
        /* some data of a choice case exist, implicit nodes are none */
        while ((iter = lys_getnext_data(iter, first, &last, snode, NULL)) && (iter->flags & LYD_DEFAULT)) {}
        if (iter) {
            return LY_SUCCESS;
        }
]=])
replace_once([=[
        uint32_t val_opts)
{
    const struct lysc_when *disabled;

    if (snode->nodetype == LYS_CHOICE) {
]=] [=[
        uint32_t val_opts)
{
    const struct lysc_when *disabled;
    const struct lysc_node *last = NULL;
    const struct lyd_node *iter = NULL;

    if (snode->nodetype == LYS_CHOICE) {
]=])

# The default nodes of a nested choice stayed when the case around it had ended.
replace_range([=[
    const struct lysc_node *schema;
    struct lysc_node_choice *choic;
    struct lyd_node *iter = NULL;
]=] [=[
        /* there are only default nodes of the case meaning it does not exist and neither should any default nodes
]=] [=[
    ly_bool node_autodel = 0;

    assert((*node)->flags & LYD_DEFAULT);

    if (cam_case_ended((*node)->schema, *first)) {
        if (cam_stays(*node, 0)) {
            cam_remove_defaults(*node, 0, 0, diff);
            return 0;
        }
]=])

# Whether an entry is a duplicate depends on the final type of a union value.
replace_once([=[
        if (node->flags & LYD_NEW) {
            /* then check new node instance duplicities */
]=] [=[
        if ((node->flags & LYD_NEW) && !cam_entry_can_change(node)) {
            /* then check new node instance duplicities */
]=])
# A duplicate was accepted if a validation that goes on after an error was repeated.
replace_once([=[
            /* this node is valid */
            node->flags &= ~LYD_NEW;
]=] [=[
            /* this node is valid, or checked again next time */
            node->flags &= ~LYD_NEW;
            node->flags |= r ? CAM_DUPLICATE : 0;
]=])

# Data from an extension, such as a mounted schema, ends the walk of the whole
# top-level tree. Its callback validates all of the mounted siblings. Skip only
# those, so that the nodes after them are validated too.
replace_once([=[
            /* validate using the extension instance callback */
            return lyd_validate_tree_ext(node, NULL, ext_val);
]=] [=[
            /* validate using the extension instance callback, once for all the siblings */
            if (!node->prev->next || !(node->prev->flags & LYD_EXT)) {
                r = lyd_validate_tree_ext(node, NULL, ext_val);
                LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
            }
            LYD_TREE_DFS_continue = 1;
            goto next_node;
]=])
# The pinned engine resolves conditions after each module, before later modules
# add their defaults. Resolve them once, after every selected module. Parsing
# comes through here too (see lyd_parse below), so no caller supplies queues.
replace_once([=[
    assert(tree && ctx);
    assert((node_when_p && node_types_p && meta_types_p && ext_val_p) ||
            (!node_when_p && !node_types_p && !meta_types_p && !ext_val_p));
]=] [=[
    assert(tree && ctx);
    assert(!node_when_p && !node_types_p && !meta_types_p && !ext_val_p);
]=])
replace_once([=[
    struct ly_ht *getnext_ht = NULL;

    assert(tree && ctx);
]=] [=[
    struct ly_ht *getnext_ht = NULL;
    struct cam_cases cases = {.save = 1};

    assert(tree && ctx);
]=])
replace_once([=[
    next = *tree;
    while (1) {
        if (val_opts & LYD_VALIDATE_PRESENT) {
]=] [=[
    if (*tree) {
        cam_strip_any_defaults(*tree, module);
    }
repeat:
    next = *tree;
    while (1) {
        if (val_opts & LYD_VALIDATE_PRESENT) {
]=])
replace_once([=[
        /* finish incompletely validated terminal values/attributes and when conditions */
        r = lyd_validate_unres(first2, mod, LYD_TYPE_DATA_YANG, node_when_p, 0, node_types_p, meta_types_p,
                ext_val_p, val_opts, diff);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
    }
]=] [=[
        /* Keep extension callbacks in their original module. Resolve conditions
         * and references only once all modules have contributed defaults. */
        r = lyd_validate_unres(first2, mod, LYD_TYPE_DATA_YANG, NULL, 0, NULL, NULL, ext_val_p, val_opts, diff);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
        if (!(val_opts & LYD_VALIDATE_PRESENT)) {
            next = *tree;
        }
    }

    if (*tree) {
        *tree = lyd_first_sibling(*tree);
    }
    r = cam_resolve_when(tree, NULL, &node_when, 0, &node_types, &meta_types, val_opts, rc ? 1 : 0, diff, &cases);
    LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
    if (cases.again) {
        /* add the default case, and remove other defaults, as for new data */
        ly_set_clean(&node_types, NULL);
        ly_set_clean(&meta_types, NULL);
        ly_set_clean(&mod_set, NULL);
        ly_set_clean(&getnext_ht_set, lyd_val_getnext_ht_set_free);
        i = 0;
        goto repeat;
    }
    r = lyd_validate_unres(tree, NULL, LYD_TYPE_DATA_YANG, NULL, 0, &node_types, &meta_types, NULL, val_opts, diff);
    LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
]=])
replace_once([=[
cleanup:
    ly_set_erase(&node_when, NULL);
    ly_set_erase(&node_types, NULL);
    ly_set_erase(&meta_types, NULL);
    ly_set_erase(&ext_val, free);
    ly_set_erase(&mod_set, NULL);
]=] [=[
cleanup:
    ly_set_erase(&cases.hidden, cam_show_hidden);
    ly_set_erase(&cases.ended, cam_show_ended);
    ly_set_erase(&node_when, NULL);
    ly_set_erase(&node_types, NULL);
    ly_set_erase(&meta_types, NULL);
    ly_set_erase(&ext_val, free);
    ly_set_erase(&mod_set, NULL);
]=])
# A missing mandatory node or minimum can depend on a failed explicit when.
# Propagate an incomplete evaluation, as for must, instead of converting it
# to an internal error that hides the original validation failure.
replace_once([=[
        /* all other when must be resolved by now */
        LOGINT(snode->module->ctx);
        rc = LY_EINT;
]=] [=[
        LOGERR(snode->module->ctx, LY_EINCOMPLETE, "Unresolved when condition on %s.", snode->name);
]=])
# A temporary node that checks the condition of a missing mandatory node is no given child of
# the containers around it, so it must not clear their recorded true conditions or mark them new.
replace_once([=[
    struct lyd_node *tree, *dummy = NULL;
    uint32_t xp_opts;
]=] [=[
    struct lyd_node *tree, *dummy = NULL;
    uint32_t xp_opts;
    ly_bool was_dflt = parent && (parent->flags & LYD_DEFAULT);
]=])
replace_once([=[
    /* create dummy opaque node */
    rc = lyd_new_opaq((struct lyd_node *)parent, snode->module->ctx, snode->name, NULL, NULL, snode->module->name, &dummy);
    LY_CHECK_GOTO(rc, cleanup);
]=] [=[
    /* create dummy opaque node */
    rc = lyd_new_opaq(NULL, snode->module->ctx, snode->name, NULL, NULL, snode->module->name, &dummy);
    LY_CHECK_GOTO(rc, cleanup);
    dummy->flags = LYD_DEFAULT;
    if (parent) {
        lyd_insert_node((struct lyd_node *)parent, NULL, dummy, LYD_INSERT_NODE_LAST);
    }
]=])
replace_once([=[
cleanup:
    lyd_free_tree(dummy);
    return rc;
}

/**
 * @brief Validate mandatory node existence.
]=] [=[
cleanup:
    lyd_free_tree(dummy);
    if (parent && !was_dflt) {
        ((struct lyd_node *)parent)->flags &= ~LYD_DEFAULT;
    }
    return rc;
}

/**
 * @brief Validate mandatory node existence.
]=])
# Preserve the validation diagnostics in MultiError mode when a subsequent
# constraint depends on an explicit node whose when failed.
replace_once([=[
            r = lyd_validate_final_r(first, NULL, NULL, mod, NULL, val_opts, 0, 0, getnext_ht);
            LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
]=] [=[
            r = lyd_validate_final_r(first, NULL, NULL, mod, NULL, val_opts, 0, 0, getnext_ht);
            if ((rc == LY_EVALID) && (r == LY_EINCOMPLETE)) {
                continue;
            }
            LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
]=])
# The XPath evaluator needs to know which condition it is resolving. A condition on
# state data sees state data, also that of a choice or "uses", which is evaluated for
# a parent that can be configuration.
replace_once([=[
            r = lyxp_eval(LYD_CTX(node), when->cond, schema->module, LY_VALUE_SCHEMA_RESOLVED, when->prefixes,
                    ctx_node, ctx_node, tree, NULL, &xp_set, LYXP_SCHEMA | xpath_opts);
]=] [=[
            r = cam_xpath_eval(LYD_CTX(node), when->cond, schema->module, LY_VALUE_SCHEMA_RESOLVED, when->prefixes,
                    ctx_node, ctx_node, tree, NULL, &xp_set, LYXP_SCHEMA | xpath_opts |
                    ((schema->flags & LYS_CONFIG_R) ? LYXP_ACCESS_TREE_ALL : 0), when, NULL);
]=])
# Adding defaults to data that had some before the last change uses these rules too.
replace_once([=[
/**
 * @brief Auto-delete leaf-list default instances to prevent validation errors.
]=] [=[
ly_bool
cam_has_opaque(const struct lyd_node *siblings, const struct lysc_node *schema)
{
    const struct lyd_node *node;

    LY_LIST_FOR(lyd_first_sibling(siblings), node) {
        if (!node->schema && cam_opaq_matches_schema(node, schema)) {
            if (schema && (schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) && cam_is_empty_json_array_opaq(node)) {
                continue;
            }
            return 1;
        }
    }
    return 0;
}

ly_bool
cam_stays(const struct lyd_node *node, ly_bool keep_state)
{
    const struct lyd_node *child;

    LY_CHECK_RET(!node->schema, 1);
    LY_CHECK_RET(!(node->flags & LYD_DEFAULT) || (keep_state && (node->schema->flags & LYS_CONFIG_R)), 1);
    LY_CHECK_RET(node->schema->nodetype != LYS_CONTAINER, 0);
    LY_CHECK_RET(cam_node_has_printable_meta(node), 1);
    LY_LIST_FOR(lyd_child(node), child) {
        LY_CHECK_RET(cam_stays(child, keep_state), 1);
    }
    return 0;
}

void
cam_mark_new(struct lyd_node *node)
{
    if (cam_stays(node, 0)) {
        node->flags &= ~(LYD_WHEN_TRUE | CAM_CHECKED);
        node->flags |= LYD_NEW;
    }
}

void
cam_mark_imported_default(struct lyd_node *node)
{
    if (node && node->schema && (node->flags & LYD_DEFAULT) && !cam_stays(node, 0)) {
        node->flags |= LYD_NEW | CAM_IMPORTED_DFLT;
    }
}

void
cam_mark_implicit(struct lyd_node *node)
{
    for ( ; node && (node->flags & LYD_DEFAULT) && !cam_stays(node, 0); node = node->parent) {
        node->flags &= ~(LYD_WHEN_TRUE | CAM_CHECKED);
        node->flags |= LYD_NEW;
    }
}

LY_ERR
cam_has_no_defaults(const struct lyd_node *node, ly_bool keep_state, ly_bool *none)
{
    *none = 0;
    LY_CHECK_RET((!(node->flags & LYD_DEFAULT) && !cam_is_gone(node)) || !cam_stays(node, keep_state), LY_SUCCESS);
    for ( ; !*none && node && ((node->flags & LYD_DEFAULT) || cam_is_gone(node)); node = node->parent) {
        LY_CHECK_RET(cam_default_ended(node, lyd_first_sibling(node), none));
    }
    return LY_SUCCESS;
}

static ly_bool
cam_is_xml_ws(const char *val)
{
    for ( ; val && *val; ++val) {
        if ((*val != ' ') && (*val != '\t') && (*val != '\n') && (*val != '\r')) {
            return 0;
        }
    }
    return 1;
}

static ly_bool
cam_fits_schema(const struct lyd_node *node, const struct lysc_node *snode)
{
    const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)node;
    const struct lyd_node *iter;
    uint32_t raw_hints, hints;

    LY_CHECK_RET(!snode, 0);
    raw_hints = opaq->hints & CAM_OPAQ_HINTS_MASK;
    hints = (raw_hints == LYD_HINT_DATA) ? 0 : raw_hints;
    if (((opaq->hints & CAM_OPAQ_RAW_JSON) && (snode->nodetype != LYS_ANYXML)) ||
            ((hints & LYD_NODEHINT_LEAFLIST) && (snode->nodetype != LYS_LEAFLIST)) ||
            ((hints & LYD_NODEHINT_LIST) && (snode->nodetype != LYS_LIST)) ||
            ((hints & LYD_NODEHINT_CONTAINER) && !(snode->nodetype & (LYS_CONTAINER | LYS_ANYDATA | LYS_ANYXML))) ||
            (opaq->child && !(snode->nodetype & (LYS_CONTAINER | LYS_LIST | LYS_ANYDATA | LYS_ANYXML)))) {
        return 0;
    }
    if (opaq->value && opaq->value[0] && ((opaq->format != LY_VALUE_XML) || !cam_is_xml_ws(opaq->value)) &&
            ((snode->nodetype & (LYS_CONTAINER | LYS_LIST)) || (snode->nodetype == LYS_ANYDATA))) {
        return 0;
    }
    if ((opaq->format == LY_VALUE_JSON) && (raw_hints != LYD_HINT_DATA)) {
        if (((snode->nodetype == LYS_LIST) && !(hints & LYD_NODEHINT_LIST)) ||
                ((snode->nodetype == LYS_LEAFLIST) && !(hints & LYD_NODEHINT_LEAFLIST)) ||
                (((snode->nodetype == LYS_CONTAINER) || (snode->nodetype == LYS_ANYDATA)) &&
                !(hints & LYD_NODEHINT_CONTAINER))) {
            return 0;
        }
    }
    if (!(snode->nodetype & (LYS_LIST | LYS_LEAFLIST)) &&
            ((opaq->format == LY_VALUE_XML) || (raw_hints == LYD_HINT_DATA))) {
        LY_LIST_FOR(lyd_first_sibling(node), iter) {
            if ((iter != node) && !iter->schema && (lyd_node_module(iter) == snode->module) &&
                    !strcmp(LYD_NAME(iter), snode->name)) {
                return 0;
            }
        }
    }
    return 1;
}

uint16_t
cam_node_side(const struct lyd_node *node)
{
    const struct lyd_node *op_node = lyd_parent(node);
    const struct lysc_node *operation = !op_node ? NULL :
            (op_node->schema ? op_node->schema : cam_opaque_schema(op_node->parent, op_node)), *input, *output;
    const char *name = LYD_NAME(node);
    uint32_t opaq_hints;

    LY_CHECK_RET(node->schema, node->schema->flags & (LYS_IS_INPUT | LYS_IS_OUTPUT));
    LY_CHECK_RET(!operation || !(operation->nodetype & (LYS_RPC | LYS_ACTION)), 0);
    opaq_hints = ((const struct lyd_node_opaq *)node)->hints;
    if (opaq_hints & CAM_OPAQ_INPUT) {
        return LYS_IS_INPUT;
    }
    if (opaq_hints & CAM_OPAQ_OUTPUT) {
        return LYS_IS_OUTPUT;
    }
    LY_CHECK_RET(!lyd_node_module(node), 0);
    input = cam_find_schema(operation, lyd_node_module(node), name, strlen(name), 0);
    output = cam_find_schema(operation, lyd_node_module(node), name, strlen(name), LYS_GETNEXT_OUTPUT);
    input = cam_fits_schema(node, input) ? input : NULL;
    output = cam_fits_schema(node, output) ? output : NULL;
    LY_CHECK_RET(!input == !output, 0);
    return input ? LYS_IS_INPUT : LYS_IS_OUTPUT;
}

/* Whether the entries of a leaf-list are its defaults. If the user orders them, also their
 * order is the one of the schema. */
static LY_ERR
cam_are_defaults(const struct lyd_node *siblings, const struct lysc_node *schema, ly_bool *same)
{
    const struct lysc_node_leaflist *list = (const struct lysc_node_leaflist *)schema;
    const struct lysc_value *dflt;
    struct lyd_node *entry, *node;
    LY_ARRAY_COUNT_TYPE count = 0;
    ly_bool differs;

    *same = 0;
    LYD_LIST_FOR_INST(siblings, schema, entry) {
        LY_CHECK_RET(!(entry->flags & LYD_DEFAULT) || (count == LY_ARRAY_COUNT(list->dflts)), LY_SUCCESS);
        dflt = &list->dflts[count++];
        if (lysc_is_userordered(schema)) {
            LY_CHECK_RET(lyd_create_term(schema, entry, dflt->str, strlen(dflt->str) * 8, 1, 1, NULL,
                    LY_VALUE_SCHEMA_RESOLVED, dflt->prefixes, LYD_HINT_SCHEMA, NULL, &node));
            differs = lyd_compare_single(entry, node, 0) ? 1 : 0;
            lyd_free_tree(node);
            LY_CHECK_RET(differs, LY_SUCCESS);
        }
    }
    *same = (count == LY_ARRAY_COUNT(list->dflts)) ? 1 : 0;
    return LY_SUCCESS;
}

/* Whether a default node is not in use any more: there is a given entry of the
 * leaf-list, an opaque node for it, or a given node in another case, or its case is
 * not the default one. If the default entries were changed, all are added again. */
LY_ERR
cam_default_ended(const struct lyd_node *node, const struct lyd_node *siblings, ly_bool *ended)
{
    const struct lysc_node *schema = node->schema, *scase, *parent, *last;
    const struct lyd_node *iter;
    ly_bool same = 1;

    *ended = 1;
    LY_CHECK_RET(cam_has_opaque(siblings, schema), LY_SUCCESS);
    if (schema->nodetype == LYS_LEAFLIST) {
        LY_CHECK_RET(cam_are_defaults(siblings, schema, &same));
        LY_CHECK_RET(!same, LY_SUCCESS);
    }
    for (scase = schema->parent; scase && (scase->nodetype == LYS_CASE); scase = scase->parent->parent) {
        LY_CHECK_RET(cam_opaque_case(siblings, scase->parent, scase), LY_SUCCESS);
        iter = NULL;
        last = NULL;
        while ((iter = lys_getnext_data(iter, siblings, &last, scase->parent, NULL))) {
            for (parent = iter->schema->parent; (parent != scase) && (parent != scase->parent); parent = parent->parent) {}
            LY_CHECK_RET((parent != scase) && cam_is_given(iter), LY_SUCCESS);
        }
    }
    *ended = cam_case_ended(schema, siblings);
    return LY_SUCCESS;
}

/* Remove the defaults from a node that stays. */
static void
cam_remove_defaults(struct lyd_node *parent, ly_bool keep_state, ly_bool only_new, struct lyd_node **diff)
{
    struct lyd_node *node, *next;

    LY_CHECK_RET(!parent->schema || !(parent->schema->nodetype & LYD_NODE_INNER), );
    LY_LIST_FOR_SAFE(lyd_child(parent), next, node) {
        if (cam_stays(node, keep_state) || (only_new && !(node->flags & LYD_NEW))) {
            cam_remove_defaults(node, keep_state, only_new, diff);
        } else {
            lyd_validate_autodel_node_del(lyd_node_child_p(parent), node, NULL, 0, NULL, NULL, NULL, diff);
        }
    }
}

LY_ERR
cam_assume_when(struct lyd_node *node, struct ly_set *node_when)
{
    node->flags |= (cam_stays(node, 0) && !(node->flags & LYD_WHEN_TRUE)) ? CAM_ASSUMED_WHEN : 0;
    node->flags |= LYD_WHEN_TRUE;
    return ly_set_add(node_when, node, 1, NULL);
}

LY_ERR
cam_renew_defaults(struct lyd_node **first, const struct lys_module *mod, struct ly_set *node_when, uint32_t impl_opts,
        struct lyd_node **diff)
{
    struct lyd_node *node, *next;
    const struct lysc_node *schema = NULL;
    ly_bool ended = 0, keep_state = (impl_opts & LYD_IMPLICIT_NO_STATE) ? 1 : 0;

    LY_LIST_FOR_SAFE(*first, next, node) {
        if (!node->schema || !(node->flags & LYD_DEFAULT) || (mod && (lyd_owner_module(node) != mod)) ||
                (keep_state && (node->schema->flags & LYS_CONFIG_R))) {
            continue;
        }
        if (node->schema != schema) {
            /* once for all entries of a leaf-list */
            schema = node->schema;
            LY_CHECK_RET(cam_default_ended(node, *first, &ended));
        }
        if (ended && cam_stays(node, keep_state)) {
            cam_remove_defaults(node, keep_state, 0, diff);
        } else if (ended) {
            if ((node == *first) && !node->parent) {
                *first = next ? next : ((node->prev != node) ? node->prev : NULL);
            }
            lyd_validate_autodel_node_del(first, node, NULL, 0, NULL, NULL, NULL, diff);
        } else if (node_when && lysc_has_when(schema)) {
            LY_CHECK_RET(cam_assume_when(node, node_when));
        }
    }
    return LY_SUCCESS;
}

static ly_bool
cam_mark_imported_defaults(struct lyd_node *first)
{
    struct lyd_node *node;
    ly_bool any = 0, sub;

    LY_LIST_FOR(first, node) {
        sub = 0;
        if (node->schema && (node->schema->nodetype & LYD_NODE_INNER)) {
            sub = cam_mark_imported_defaults(lyd_child(node));
        }
        if (sub || (node->schema && (node->flags & LYD_DEFAULT) && (node->flags & CAM_IMPORTED_DFLT) && !cam_stays(node, 0))) {
            node->flags |= CAM_PRE_NODE;
            any = 1;
        }
    }
    return any;
}

static void
cam_clear_pre_flag(struct lyd_node *first)
{
    struct lyd_node *node;

    LY_LIST_FOR(first, node) {
        if (node->flags & (CAM_PRE_NODE | CAM_IMPORTED_DFLT)) {
            if (node->schema && (node->schema->nodetype & LYD_NODE_INNER)) {
                cam_clear_pre_flag(lyd_child(node));
            }
            node->flags &= ~(CAM_PRE_NODE | CAM_IMPORTED_DFLT);
        }
    }
}

static void
cam_prune_imported_defaults(struct lyd_node **orig_first, const struct lyd_node *copy_first)
{
    struct lyd_node *orig, *next, *match;
    const struct lyd_node *iter;
    uint32_t idx, seen;
    ly_bool is_new_dflt, had_child;

    if (!orig_first || !*orig_first) {
        return;
    }
    LY_LIST_FOR_SAFE(*orig_first, next, orig) {
        if (!(orig->flags & CAM_PRE_NODE)) {
            continue;
        }
        orig->flags &= ~CAM_PRE_NODE;
        is_new_dflt = orig->schema && (orig->flags & LYD_DEFAULT) && (orig->flags & CAM_IMPORTED_DFLT) && !cam_stays(orig, 0);
        match = NULL;
        if (copy_first && orig->schema) {
            if (is_new_dflt) {
                if (orig->schema->nodetype == LYS_LEAFLIST) {
                    lyd_find_sibling_first(copy_first, orig, &match);
                } else {
                    lyd_find_sibling_schema(copy_first, orig->schema, &match);
                }
            } else if (orig->flags & LYD_DEFAULT) {
                lyd_find_sibling_schema(copy_first, orig->schema, &match);
            } else {
                idx = 0;
                for (iter = *orig_first; iter && (iter != orig); iter = iter->next) {
                    if ((iter->schema == orig->schema) && !(iter->flags & LYD_DEFAULT)) {
                        ++idx;
                    }
                }
                seen = 0;
                LY_LIST_FOR(copy_first, iter) {
                    if ((iter->schema == orig->schema) && !(iter->flags & LYD_DEFAULT)) {
                        if (seen == idx) {
                            match = (struct lyd_node *)iter;
                            break;
                        }
                        ++seen;
                    }
                }
            }
        }
        if (is_new_dflt && !match) {
            if ((orig == *orig_first) && !orig->parent) {
                *orig_first = next ? next : ((orig->prev != orig) ? orig->prev : NULL);
            }
            lyd_free_tree(orig);
            continue;
        }
        if (orig->schema && (orig->schema->nodetype & LYD_NODE_INNER)) {
            had_child = lyd_child(orig) != NULL;
            cam_prune_imported_defaults(lyd_node_child_p(orig), match ? lyd_child(match) : NULL);
            if (is_new_dflt && had_child && !lyd_child(orig) && !cam_stays(orig, 0)) {
                if ((orig == *orig_first) && !orig->parent) {
                    *orig_first = next ? next : ((orig->prev != orig) ? orig->prev : NULL);
                }
                lyd_free_tree(orig);
                continue;
            }
        }
        if (is_new_dflt) {
            orig->flags &= ~(LYD_NEW | CAM_IMPORTED_DFLT);
        }
    }
}

/* Remove newly imported implicit defaults that do not belong under the target's effective
 * defaults, evaluating against a refreshed temporary clone without mutating unrelated target defaults. */
LY_ERR
cam_drop_false_defaults(struct lyd_node **tree)
{
    struct lyd_node *copy = NULL;
    uint32_t *prev_lo = NULL, temp_lo = 0;
    ly_bool quiet = 0;
    LY_ERR rc = LY_SUCCESS;

    if (!tree || !*tree) {
        return LY_SUCCESS;
    }
    *tree = lyd_first_sibling(*tree);
    if (!cam_mark_imported_defaults(*tree)) {
        return LY_SUCCESS;
    }

    prev_lo = ly_temp_log_options(&temp_lo);
    quiet = 1;
    LY_CHECK_GOTO(rc = lyd_dup_siblings(*tree, NULL, LYD_DUP_RECURSIVE | LYD_DUP_WITH_FLAGS, &copy), cleanup);
    rc = lyd_new_implicit_all(&copy, LYD_CTX(*tree), 0, NULL);
    if (rc != LY_EMEM) {
        rc = LY_SUCCESS;
    }
    LY_CHECK_GOTO(rc, cleanup);

    cam_prune_imported_defaults(tree, copy ? lyd_first_sibling(copy) : NULL);
    if (*tree) {
        *tree = lyd_first_sibling(*tree);
    }

cleanup:
    if (quiet) {
        ly_temp_log_options(prev_lo);
    }
    if (*tree) {
        cam_clear_pre_flag(*tree);
    }
    lyd_free_siblings(copy);
    return rc;
}

/**
 * @brief Auto-delete leaf-list default instances to prevent validation errors.
]=])
# The data can have defaults from before their last change.
replace_once([=[
            r = lyd_new_implicit(lyd_parent(*first2), first2, NULL, mod, NULL, NULL, NULL, impl_opts, getnext_ht, diff);
]=] [=[
            r = lyd_new_implicit(lyd_parent(*first2), first2, NULL, mod, NULL, NULL, NULL,
                    impl_opts | CAM_IMPLICIT_RENEW, getnext_ht, diff);
]=])
replace_once([=[
            r = lyd_new_implicit(node, lyd_node_child_p(node), NULL, NULL, NULL, NULL, NULL, impl_opts, getnext_ht, diff);
]=] [=[
            r = cam_has_no_defaults(node, 0, &none);
            LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
            if (!none) {
                r = lyd_new_implicit(node, lyd_node_child_p(node), NULL, NULL, NULL, NULL, NULL,
                        impl_opts | CAM_IMPLICIT_RENEW, getnext_ht, diff);
            } else {
                cam_remove_defaults(node, (impl_opts & LYD_IMPLICIT_NO_STATE) ? 1 : 0, 0, diff);
            }
]=])
replace_once([=[
    struct lyplg_type *plg_type;
    struct lyd_node *node;
    uint32_t impl_opts;
]=] [=[
    struct lyplg_type *plg_type;
    struct lyd_node *node;
    uint32_t impl_opts;
    ly_bool none;
]=])
# A validation that fails ends before all nodes are checked, or all defaults are updated.
replace_once([=[
LY_ERR
lyd_validate(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx, uint32_t val_opts,
]=] [=[
/* After an error, nothing in the data is new any more, but all that was not accepted is checked
 * again. The defaults are updated. */
static void
cam_end_failed(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx, uint32_t val_opts,
        struct lyd_node **diff)
{
    struct lyd_node *root, *node;
    uint32_t *prev_lo, temp_lo = 0, impl_opts = CAM_IMPLICIT_RENEW;

    *tree = *tree ? lyd_first_sibling(*tree) : NULL;
    LY_LIST_FOR(*tree, root) {
        if (module && (lyd_owner_module(root) != module)) {
            continue;
        }
        LYD_TREE_DFS_BEGIN(root, node) {
            node->flags |= (node->flags & CAM_DUPLICATE) ? LYD_NEW : 0;
            node->flags &= ~CAM_DUPLICATE;
            node->flags |= ((node->flags & LYD_NEW) || !node->schema) ? CAM_CHECKED : 0;
            LYD_TREE_DFS_END(root, node);
        }
    }

    impl_opts |= (val_opts & LYD_VALIDATE_NO_STATE) ? LYD_IMPLICIT_NO_STATE : 0;
    impl_opts |= (val_opts & LYD_VALIDATE_NO_DEFAULTS) ? LYD_IMPLICIT_NO_DEFAULTS : 0;
    impl_opts |= (val_opts & LYD_VALIDATE_PRESENT) ? CAM_IMPLICIT_PRESENT : 0;
    prev_lo = ly_temp_log_options(&temp_lo);
    cam_new_implicit(tree, module, ctx, impl_opts, diff);
    ly_temp_log_options(prev_lo);
}

LY_ERR
lyd_validate(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx, uint32_t val_opts,
]=])
replace_once([=[
    ly_set_erase(&getnext_ht_set, lyd_val_getnext_ht_set_free);
    return rc;
]=] [=[
    ly_set_erase(&getnext_ht_set, lyd_val_getnext_ht_set_free);
    if (rc && (!*tree || !(*tree)->parent)) {
        cam_end_failed(tree, module, ctx, val_opts, diff);
    }
    return rc;
]=])
replace_once([=[
        /* node's musts */
        if ((r = lyd_validate_must(node, val_opts, int_opts & ~LYD_INTOPT_SKIP_SIBLINGS, must_xp_opts))) {
            goto next_iter;
        }
]=] [=[
        /* node's musts */
        if ((r = lyd_validate_must(node, val_opts, int_opts & ~LYD_INTOPT_SKIP_SIBLINGS, must_xp_opts))) {
            goto next_iter;
        }

        if (node->schema->nodetype == LYS_ANYDATA) {
            if ((r = cam_validate_anydata_children(node, lyd_child_any(node), val_opts))) {
                goto next_iter;
            }
        }
]=])
file(WRITE "${SOURCE}" "${source}")

# Carry the evaluated when with the rest of the XPath context.
get_filename_component(directory "${SOURCE}" DIRECTORY)
set(header "${directory}/xpath.h")
file(SHA256 "${header}" digest)
if(NOT digest STREQUAL "03b9b29aa0632250dbccf69e40e3ef119225bc680c6ac8b2f2e34f5c04101c03")
    message(FATAL_ERROR "Review the libyang XPath context workaround for this version")
endif()
file(READ "${header}" source)
replace_once("    enum lyxp_node_type root_type;          /**< Type of root node. */"
             "    const struct lysc_when *when;           /**< Condition being evaluated, if any. */
    const struct lyd_node *when_node;       /**< Context node of the condition. */
    ly_bool when_wait;                      /**< The condition waits for the ones of the nodes that it reads. */
    ly_bool node_text;                      /**< Literals are the text of a node, not to be converted. */
    struct cam_operand *operand;            /**< Operand in a predicate that has one value. */
    enum lyxp_node_type root_type;          /**< Type of root node. */")
set(eval_args [=[const struct ly_ctx *ctx, const struct lyxp_expr *exp, const struct lys_module *cur_mod,
        LY_VALUE_FORMAT format, void *prefix_data, const struct lyd_node *cur_node, const struct lyd_node *ctx_node,
        const struct lyd_node *tree, const struct lyxp_var *vars, struct lyxp_set *set, uint32_t options]=])
replace_once("LY_ERR lyxp_eval(${eval_args});" "LY_ERR lyxp_eval(${eval_args});

/* Option of cam_xpath_eval(): the literals are the text of a node. */
#define CAM_NODE_TEXT 0x8000

/* Evaluate the expression of a condition, or a part of the expression of another
 * set, which has access to the same nodes. */
LY_ERR cam_xpath_eval(${eval_args},
        const struct lysc_when *when, const struct lyxp_set *caller);

struct ly_path;
struct ly_path_predicate;
struct lyd_value;
struct lyd_value_union;
struct lysc_type_leafref;
struct lysc_type_union;
LY_ERR cam_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg, const struct lyxp_set *caller,
        uint32_t options, ly_bool adopt);
LY_ERR cam_add_readings(const struct ly_ctx *ctx, const struct lyd_value *value, const struct lyd_node *tree,
        struct ly_set *texts);
LY_ERR cam_same_readings(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2,
        ly_bool *same);
LY_ERR cam_settle_at(const struct lyd_value *value, const struct lyd_node *target, const struct lyd_node *tree,
        struct lyd_value *settled, ly_bool *valid);
LY_ERR cam_read_at(const struct lyd_value *value, const struct lyd_node *target, const struct lyd_node *tree,
        struct lyd_value *read, ly_bool *same);
LY_ERR cam_find_sibling(const struct lyd_node *siblings, const struct lyd_node *wanted, struct lyd_node **match);
LY_ERR cam_union_member(const struct ly_ctx *ctx, const struct lysc_type_union *type, uint32_t index,
        const struct lyd_value_union *value, struct lyd_value *member);
LY_ERR cam_union_reset(const struct ly_ctx *ctx, struct lyd_value *value);
ly_bool cam_union_try(const struct lysc_type_union *type, const struct lyd_value_union *value, uint32_t round,
        uint32_t *index);
ly_bool cam_needs_instance(const struct lysc_type *type);
ly_bool cam_can_change(const struct lysc_type *type);
ly_bool cam_keeps_type(const struct lysc_type *type, struct lyd_value *value);
ly_bool cam_type_names_modules(const struct lysc_type *type);
LY_ERR cam_compile_key(const struct lysc_node *schema, const char *text, uint32_t len, LY_VALUE_FORMAT format,
        void *prefix_data, ly_bool log, struct ly_path_predicate *key);
LY_ERR cam_create_key(const struct lysc_node *schema, const struct ly_path_predicate *key, ly_bool store_only,
        struct lyd_node **node);
ly_bool cam_path_typed(const struct ly_path *path);
LY_ERR cam_print_key(const struct lysc_node *schema, const struct ly_path_predicate *key, LY_VALUE_FORMAT format,
        void *prefix_data, const char **text);
LY_ERR cam_adopt_keys(struct ly_path *path, const struct lyd_node *node, const struct lyd_node *tree, ly_bool *changed);

/* Private node flags: a node does not exist for any expression or reference, and
 * validation removes it. Its condition is false, or it is a container whose case has
 * ended with the last given node in it. */
#define CAM_WHEN_FALSE 0x20u
#define CAM_CASE_ENDED 0x100u
#define CAM_HIDDEN (CAM_WHEN_FALSE | CAM_CASE_ENDED)

/* A new node that a validation which failed has checked. So it is not newer than others, but it
 * was not accepted. During the validation, only duplicates are marked, as one that goes on after
 * an error reports them once. */
#define CAM_CHECKED 0x400u
#define CAM_DUPLICATE 0x800u
#define CAM_IMPLICIT_CONT 0x4000u

/* Whether the node or an ancestor is hidden. */
ly_bool cam_is_hidden(const struct lyd_node *node);
ly_bool cam_is_gone(const struct lyd_node *node);

/* Option of lyd_new_implicit() for data that can have defaults and have changed since. */
#define CAM_IMPLICIT_RENEW 0x80000000

/* Only the modules that have data. */
#define CAM_IMPLICIT_PRESENT 0x40000000

/* Remove the default siblings that are not in use any more, and check the conditions of the
 * other ones again. first can be any sibling afterwards if all nodes of the module are gone. */
LY_ERR cam_renew_defaults(struct lyd_node **first, const struct lys_module *mod, struct ly_set *node_when,
        uint32_t impl_opts, struct lyd_node **diff);

/* Whether a default node is not in use any more. */
LY_ERR cam_default_ended(const struct lyd_node *node, const struct lyd_node *siblings, ly_bool *ended);

/* The side of an operation that a child of it is in, 0 if an opaque node does not tell it. */
uint16_t cam_node_side(const struct lyd_node *node);

/* Find the node of a choice or case, but not of the case except, that an opaque sibling names. */
const struct lysc_node *cam_opaque_case(const struct lyd_node *siblings, const struct lysc_node *in,
        const struct lysc_node *except);

/* Whether there is an opaque node for the schema node. */
ly_bool cam_has_opaque(const struct lyd_node *siblings, const struct lysc_node *schema);

/* Whether node or an ancestor is an anyxml node. */
ly_bool cam_tree_in_anyxml(const struct lyd_node *node);

/* Strip unused implicit defaults inside anyxml/anydata subtrees. */
void cam_strip_any_defaults(struct lyd_node *first, const struct lys_module *module);

/* Whether an opaque node stores an empty JSON array. */
ly_bool cam_is_empty_json_array_opaq(const struct lyd_node *node);

/* Whether a schema node carries any non-internal (printable) RFC 7952 metadata. */
ly_bool cam_node_has_printable_meta(const struct lyd_node *node);

/* Return internal yang:cam_ll_meta_len metadata on node, if present. */
const struct lyd_meta *cam_find_ll_meta_len_entry(const struct lyd_node *node);

/* Find an opaque @name sibling matching the JSON metadata key of node. */
const struct lyd_node *cam_find_opaq_meta_sibling(const struct lyd_node *first_sib, const struct lyd_node *node);

/* Strip non-staying implicit default descendants recursively. */
void cam_strip_defaults(struct lyd_node *node);

/* Promote a newly applicable literal opaque @name sibling onto a modeled node inside anyxml. */
LY_ERR cam_promote_anyxml_meta(struct lyd_node *target);

/* Reconcile annotations between a new node and a higher-priority old node. */
LY_ERR cam_reconcile_node_annotations(struct lyd_node *new_node, const struct lyd_node *old_node);

/* Mark pre-merge target @name opaque metadata nodes so target annotations win on merge conflicts. */
void cam_mark_target_meta_opaq(struct lyd_node *first);

/* Resolve an opaque node inside anyxml (or ordinary opaque node) to its schema node, or NULL. */
const struct lysc_node *cam_anyxml_opaq_snode(const struct lyd_node *opaq);

/* Whether an opaque sibling matches a schema node (including prefixed names inside anyxml). */
ly_bool cam_opaq_matches_schema(const struct lyd_node *opaq, const struct lysc_node *schema);

/* Validate that detaching a subtree out of anyxml will not create duplicate JSON members. */
LY_ERR cam_check_unlink_tree(const struct lyd_node *node);

/* Validate that inserting a subtree into anyxml will not create duplicate JSON members. */
LY_ERR cam_check_insert_into_anyxml(const struct lyd_node *node);

/* Check whether a byte slice is a valid RFC 7950 YANG identifier. */
ly_bool cam_is_yang_ident_len(const char *s, size_t len);

/* Validate RFC 7951 section 5.5 shape of anydata children. */
LY_ERR cam_validate_anydata_children(const struct lyd_node *parent, const struct lyd_node *first, uint32_t val_opts);

/* Restore same-module anydata @metadata names when a detached subtree re-enters anyxml. */
void cam_canonicalize_into_anyxml(struct lyd_node *node);

/* Promote any newly applicable sibling @name opaque metadata across a merged tree. */
LY_ERR cam_promote_tree_meta(struct lyd_node *first);

/* Whether a node is not removed together with the defaults around it: a given node, a default of
 * state data if they are kept, or a container with such a node or with metadata. The metadata of an
 * empty container is data of the caller, but it selects no case. */
ly_bool cam_stays(const struct lyd_node *node, ly_bool keep_state);

/* Whether a container that stays has no defaults, because its case or one around it has ended. */
LY_ERR cam_has_no_defaults(const struct lyd_node *node, ly_bool keep_state, ly_bool *none);

/* Mark a node as new in its tree, if it is no default. Validation has not accepted it there yet,
 * so it reports a false condition of the node. */
void cam_mark_new(struct lyd_node *node);

/* Mark a non-staying default node as newly imported by Merge or UserOrderedList insert. */
void cam_mark_imported_default(struct lyd_node *node);

/* Mark a default node, and those around it, as new before it gets data that stays. */
void cam_mark_implicit(struct lyd_node *node);

/* Update the defaults of a module, or of all. */
LY_ERR cam_new_implicit(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx,
        uint32_t implicit_options, struct lyd_node **diff);

/* Check the condition of a node when all defaults are there. Until then it is true. */
LY_ERR cam_assume_when(struct lyd_node *node, struct ly_set *node_when);

/* Find a data node by its module and name. */
const struct lysc_node *cam_find_schema(const struct lysc_node *parent, const struct lys_module *mod, const char *name,
        uint32_t name_len, uint32_t options);")
# XPath numbers have the precision of a double. More makes other results.
replace_once("        long double num;                /**< Object of the floating-point number. */"
             "        double num;                     /**< Object of the floating-point number. */")
file(WRITE "${header}" "${source}")

# For //name, the initial child expansion is only a traversal frontier.
# Wait on conditions of actual matches and their ancestors. An unrelated
# conditional sibling must not prevent the expression from resolving.
set(xpath "${directory}/xpath.c")
file(SHA256 "${xpath}" digest)
if(NOT digest STREQUAL "fc5b382e7510a25a11f6b002fc9d74ec44dec55ff1d91fc32af535adbe8e4310")
    message(FATAL_ERROR "Review the libyang descendant XPath workaround for this version")
endif()
file(READ "${xpath}" source)
replace_once("#include \"hash_table.h\"\n" "#include \"hash_table.h\"\n#include \"hash_table_internal.h\"\n")
replace_once("    rc = xpath_pi_node(set, LYXP_AXIS_CHILD, options);"
             "    rc = xpath_pi_node(set, LYXP_AXIS_CHILD, options | LYXP_IGNORE_WHEN);")
replace_once("    new->cur_node = set->cur_node;"
             "    new->cur_node = set->cur_node;
    new->when = set->when;
    new->when_node = set->when_node;
    new->when_wait = set->when_wait;
    new->node_text = set->node_text;
    new->operand = set->operand;")
replace_once("LY_ERR
lyxp_eval(${eval_args})
{" "LY_ERR
lyxp_eval(${eval_args})
{
    return cam_xpath_eval(ctx, exp, cur_mod, format, prefix_data, cur_node, ctx_node, tree, vars, set, options, NULL, NULL);
}

LY_ERR
cam_xpath_eval(${eval_args},
        const struct lysc_when *when, const struct lyxp_set *caller)
{")
replace_once("    set->root_type = lyxp_get_root_type(ctx_node, NULL, options);
    set_insert_node(set, (struct lyd_node *)ctx_node, 0, ctx_node ? LYXP_NODE_ELEM : set->root_type, 0);"
             "    set->root_type = caller ? caller->root_type : lyxp_get_root_type(ctx_node, NULL, options);
    set_insert_node(set, (struct lyd_node *)ctx_node, 0, ctx_node ? LYXP_NODE_ELEM : set->root_type, 0);")
replace_once("    set->cur_node = cur_node;"
             "    set->cur_node = cur_node;
    set->when = caller ? caller->when : when;
    set->when_node = caller ? caller->when_node : cur_node;
    set->when_wait = caller ? caller->when_wait : (when && !(options & LYXP_IGNORE_WHEN));
    set->node_text = (options & CAM_NODE_TEXT) || (caller && caller->node_text);
    options &= ~CAM_NODE_TEXT;")
replace_once("            set_fill_string(set, &exp->expr[exp->tok_pos[*tok_idx] + 1], exp->tok_len[*tok_idx] - 2);
        }"
             "            set_fill_string(set, &exp->expr[exp->tok_pos[*tok_idx] + 1], exp->tok_len[*tok_idx] - 2);
        }
        if (set->node_text) {
            set->format = LY_VALUE_CANON;
            set->prefix_data = NULL;
        }")
replace_once([=[
    LY_CHECK_GOTO(rc = lyxp_eval(set->ctx, val_exp, set->cur_mod, set->format, set->prefix_data, set->cur_node,
            ctx_node, set->tree, NULL, &set2, 0), cleanup);
]=] [=[
    LY_CHECK_GOTO(rc = cam_xpath_eval(set->ctx, val_exp, set->cur_mod, set->format, set->prefix_data, set->cur_node,
            ctx_node, set->tree, NULL, &set2, 0, NULL, set), cleanup);
]=])
# The search by hash took any value for a text and converted it to the type of
# the key. It evaluated the value once, although it can depend on the entry or
# on its parent.
replace_once([=[
/**
 * @brief Append a simple predicate for the node.
]=] [=[
/* Whether the value of the expression in tokens @p i to @p end depends on the
 * context node. A path that starts at the parent does not, as long as all the
 * context nodes share it. */
static ly_bool
cam_uses_context(const struct lyxp_expr *exp, uint32_t i, uint32_t end, ly_bool one_parent)
{
    uint32_t depth = 0;
    enum lyxp_token prev = LYXP_TOKEN_NONE;
    const char *name;

    for ( ; i < end; prev = exp->tokens[i++]) {
        if (exp->tokens[i] == LYXP_TOKEN_BRACK1) {
            ++depth;
        } else if (exp->tokens[i] == LYXP_TOKEN_BRACK2) {
            --depth;
        }
        if (depth || (prev == LYXP_TOKEN_OPER_PATH) || (prev == LYXP_TOKEN_OPER_RPATH) || (prev == LYXP_TOKEN_DCOLON) ||
                (prev == LYXP_TOKEN_AT)) {
            continue;
        }

        switch (exp->tokens[i]) {
        case LYXP_TOKEN_DDOT:
            if (!one_parent) {
                return 1;
            }
            break;
        case LYXP_TOKEN_DOT:
        case LYXP_TOKEN_AT:
        case LYXP_TOKEN_NAMETEST:
        case LYXP_TOKEN_NODETYPE:
        case LYXP_TOKEN_AXISNAME:
        case LYXP_TOKEN_VARREF:
            /* the value of a variable is an expression as well */
            return 1;
        case LYXP_TOKEN_FUNCNAME:
            /* without arguments, most functions use the context node or its position */
            name = exp->expr + exp->tok_pos[i];
            if (((exp->tokens[i + 2] == LYXP_TOKEN_PAR2) && ly_strncmp("current", name, exp->tok_len[i]) &&
                    ly_strncmp("true", name, exp->tok_len[i]) && ly_strncmp("false", name, exp->tok_len[i])) ||
                    !ly_strncmp("lang", name, exp->tok_len[i])) {
                return 1;
            }
            break;
        default:
            break;
        }
    }
    return 0;
}

/* Move @p i from the start of a value to the end of the predicate. LY_ENOT is
 * returned if it is not only a value, "a = b != c" compares the result of the
 * first comparison. */
static LY_ERR
cam_predicate_end(const struct lyxp_expr *exp, uint32_t *i)
{
    uint32_t depth = 0;

    for ( ; ; ++(*i)) {
        switch (exp->tokens[*i]) {
        case LYXP_TOKEN_PAR1:
        case LYXP_TOKEN_BRACK1:
            ++depth;
            break;
        case LYXP_TOKEN_BRACK2:
            if (!depth) {
                return LY_SUCCESS;
            }
        /* fallthrough */
        case LYXP_TOKEN_PAR2:
            --depth;
            break;
        case LYXP_TOKEN_OPER_LOG:
        case LYXP_TOKEN_OPER_EQUAL:
        case LYXP_TOKEN_OPER_NEQUAL:
            if (!depth) {
                return LY_ENOT;
            }
            break;
        default:
            break;
        }
    }
}

/**
 * @brief Append a simple predicate for the node.
]=])
foreach(indent IN ITEMS "            " "        ")
    replace_once("${indent}nested_pred = 1;
${indent}do {
${indent}    ++e_idx;

${indent}    if ((nested_pred == 1) && !lyxp_check_token(NULL, exp, e_idx, LYXP_TOKEN_OPER_LOG)) {
${indent}        /* higher priority than '=' */
${indent}        rc = LY_ENOT;
${indent}        goto cleanup;
${indent}    } else if (!lyxp_check_token(NULL, exp, e_idx, LYXP_TOKEN_BRACK1)) {
${indent}        /* nested predicate */
${indent}        ++nested_pred;
${indent}    } else if (!lyxp_check_token(NULL, exp, e_idx, LYXP_TOKEN_BRACK2)) {
${indent}        /* predicate end */
${indent}        --nested_pred;
${indent}    }
${indent}} while (nested_pred);
"
                 "${indent}LY_CHECK_GOTO(rc = cam_predicate_end(exp, &e_idx), cleanup);
")
endforeach()
replace_once([=[
        const struct lysc_node *ctx_scnode, const struct lyxp_set *set, const struct lysc_node *pred_node, char **pred,
        uint32_t *pred_len)
{
]=] [=[
        const struct lysc_node *ctx_scnode, const struct lyxp_set *set, const struct lysc_node *pred_node,
        struct cam_search *search)
{
]=])
replace_once([=[
    struct lyxp_set set2 = {0};
    char quot;

]=] [=[
    struct lyxp_set set2 = {0};

]=])
replace_range([=[
    /* get its atoms */
    cur_scnode = set->cur_node ? set->cur_node->schema : NULL;
]=]
              [=[
    /* get any data instance of the context node, we checked it makes no difference */
]=] [=[
    if (cam_uses_context(val_exp, 0, val_exp->used, set->used == 1)) {
        rc = LY_ENOT;
        goto cleanup;
    }

]=])
replace_once([=[
    uint32_t i;
    const struct lyd_node *siblings;
    struct lyd_node *ctx_node;
    const struct lysc_node *sparent, *cur_scnode;
    struct lyxp_expr *val_exp = NULL;
]=] [=[
    const struct lyd_node *siblings;
    struct lyd_node *ctx_node;
    struct lyxp_expr *val_exp = NULL;
]=])
replace_range([=[
    /* cast it into a string */
    LY_CHECK_GOTO(rc = lyxp_set_cast(&set2, LYXP_SET_STRING), cleanup);

    /* append the JSON predicate */
]=]
              [=[
cleanup:
    lyxp_expr_free(val_exp);
    lyxp_set_free_content(&set2);
    return rc;
}
]=] [=[
    rc = cam_add_key(search, pred_node, &set2);
]=])
replace_once("const struct lyxp_set *set, struct ly_path_predicate **predicates)" "const struct lyxp_set *set, struct cam_search *search)")
replace_once("uint32_t e_idx, val_start_idx, pred_idx = 0, *prev_lo, temp_lo = 0, pred_len = 0, nested_pred;"
             "uint32_t e_idx, val_start_idx, *prev_lo, temp_lo = 0;")
replace_once([=[
    const struct lysc_node *key;
    char *pred = NULL;
    struct lyxp_expr *exp2 = NULL;

]=] [=[
    const struct lysc_node *key;

]=])
replace_once("set, key, &pred, &pred_len), cleanup);" "set, key, search), cleanup);")
replace_once("ctx_scnode, &pred, &pred_len), cleanup);" "ctx_scnode, search), cleanup);")
replace_range([=[
    /* parse the predicate(s) */
]=]
              [=[
    /* success, the predicate must include all the needed information for hash-based search */
]=] [=[
    LY_CHECK_GOTO(rc = cam_start_search(search, ctx_scnode, set), cleanup);
]=])
# A failed allocation leaves the set empty, which would be cast to an empty text.
replace_once([=[
    set_insert_node(trg, src->val.nodes[src_idx].node, src->val.nodes[src_idx].pos, src->val.nodes[src_idx].type, 0);
]=] [=[
    set_insert_node(trg, src->val.nodes[src_idx].node, src->val.nodes[src_idx].pos, src->val.nodes[src_idx].type, 0);
    LY_CHECK_RET(!trg->used, LY_EMEM);
]=])
replace_once([=[
    ly_temp_log_options(prev_lo);
    lyxp_expr_free(exp2);
    free(pred);
    return rc;
]=] [=[
    ly_temp_log_options(prev_lo);
    return rc;
]=])
replace_once("    struct ly_path_predicate *predicates = NULL;
    int scnode_skip_pred = 0;" "    struct cam_search search = {0};
    int scnode_skip_pred = 0;")
replace_once([=[
            if (eval_name_test_try_compile_predicates(exp, tok_idx, scnode, set, &predicates)) {
                /* hashes cannot be used */
                scnode = NULL;
            }
]=] [=[
            r = LY_ENOT;
            if (!lyxp_check_token(NULL, exp, *tok_idx, LYXP_TOKEN_BRACK1) && cam_can_search(set, scnode)) {
                r = eval_name_test_try_compile_predicates(exp, tok_idx, scnode, set, &search);
            }
            LY_CHECK_ERR_GOTO(r == LY_EMEM, rc = r, cleanup);
            if (r == CAM_NO_ENTRY) {
                lyxp_set_free_content(set);
            }
            if (r) {
                /* hashes cannot be used */
                scnode = NULL;
            }
]=])
replace_once("rc = moveto_node_hash_child(set, scnode, predicates, options);"
             "rc = moveto_node_hash_child(set, scnode, search.count ? &search : NULL, options);")
replace_once([=[
    if (predicates) {
        ly_path_predicates_free(scnode->module->ctx, predicates);
    }
]=] [=[
    cam_free_search(&search);
]=])

# RFC 7950 section 7.21.5 hides every node whose existence depends on the
# condition being evaluated. Waiting for such a node would never finish.
# If the condition belongs to the context node itself, that node remains as
# a dummy without a value or children.
replace_once([=[
/**
 * @brief Cast nodes recursively to one string @p str.
]=] [=[
static ly_bool
cam_when_governs(const struct lysc_when *when, const struct lysc_node *schema)
{
    struct lysc_when **list;
    LY_ARRAY_COUNT_TYPE u;

    do {
        list = lysc_node_when(schema);
        LY_ARRAY_FOR(list, u) {
            if (list[u] == when) {
                return 1;
            }
        }
        schema = schema->parent;
    } while (schema && (schema->nodetype & (LYS_CASE | LYS_CHOICE)));

    return 0;
}

static ly_bool
cam_contains(const struct lyd_node *parent, const struct lyd_node *node)
{
    while (node && (node != parent)) {
        node = node->parent;
    }
    return node ? 1 : 0;
}

ly_bool
cam_is_hidden(const struct lyd_node *node)
{
    while (node && !(node->flags & CAM_HIDDEN)) {
        node = node->parent;
    }
    return node ? 1 : 0;
}

/* Whether the evaluation of a type has met a node whose condition is not decided. */
static THREAD_LOCAL ly_bool cam_met_pending;

/* Whether deref() follows the path of a value now. Others look for a node that they know,
 * by the text that its keys have now, so they do not need to know their type. */
static THREAD_LOCAL ly_bool cam_follows_path;

/* The node that has the data in which a node is validated: anydata, or one with mounted
 * data. NULL is the document. */
static const struct lyd_node *
cam_validated_in(const struct lyd_node *node)
{
    if (!node) {
        /* the document root, which is the context of a condition on a top-level uses */
        return NULL;
    }
    while (node->parent && !(node->flags & LYD_EXT) &&
            !(node->parent->schema && (node->parent->schema->nodetype & LYD_NODE_ANY))) {
        node = node->parent;
    }
    return node->parent;
}

/* The top-level node above the node in the data that an instance-identifier in it leads
 * through: the content of anydata, or the document. */
static const struct lyd_node *
cam_top_in_anydata(const struct lyd_node *node)
{
    while (node->parent && !(node->parent->schema && (node->parent->schema->nodetype == LYS_ANYDATA))) {
        node = node->parent;
    }
    return node;
}

/* Whether validation still has to evaluate the condition of a node. It never does that
 * inside anydata. */
static ly_bool
cam_when_pending(const struct lyd_node *node)
{
    if (!node->schema || (node->flags & LYD_WHEN_TRUE) || !lysc_has_when(node->schema)) {
        return 0;
    }
    node = cam_validated_in(node);
    return !node || !node->schema || !(node->schema->nodetype & LYD_NODE_ANY);
}

static ly_bool
cam_when_hides(const struct lyxp_set *set, const struct lyd_node *node)
{
    const struct lysc_node *schema;

    if (node->flags & CAM_HIDDEN) {
        return 1;
    } else if (!set->when) {
        return 0;
    }

    /* A missing mandatory node is represented by an opaque dummy. */
    schema = lyd_node_schema(node);
    if (schema && cam_when_governs(set->when, schema) && (cam_validated_in(node) == cam_validated_in(set->when_node))) {
        return 1;
    }
    schema = lyd_node_schema(set->when_node);
    return schema && (node != set->when_node) && cam_when_governs(set->when, schema) && cam_contains(set->when_node, node);
}

static struct lyd_value *
cam_union_value(struct lyd_value *value)
{
    /* a member can refer to a leaf that has a union type as well */
    while (value->realtype->basetype == LY_TYPE_UNION) {
        value = &value->subvalue->value;
    }
    return value;
}

/* The value of a node of an argument, which can be a leaf or metadata, with its type
 * and the element that has it. The document root has no node, and opaque and text nodes
 * have no type. */
static struct lyd_value *
cam_node_value(const struct lyxp_set *set, const struct lyxp_set *arg, uint32_t index, const struct lyd_node **node,
        const struct lysc_type **type)
{
    const struct lyxp_set_node *item = &arg->val.nodes[index];
    struct lyd_value *value;

    if (index >= arg->used) {
        return NULL;
    } else if (item->type == LYXP_NODE_META) {
        value = &((struct lyd_meta *)item->node)->value;
        *node = ((struct lyd_meta *)item->node)->parent;
        /* never a leafref, which would have another type here */
        *type = value->realtype;
        return value;
    } else if ((item->type != LYXP_NODE_ELEM) || !item->node->schema ||
            !(item->node->schema->nodetype & LYD_NODE_TERM) || cam_when_hides(set, item->node)) {
        return NULL;
    }
    *node = item->node;
    *type = ((const struct lysc_node_leaf *)item->node->schema)->type;
    return &((struct lyd_node_term *)item->node)->value;
}

/* Whether validation can reject a value of the type for the data around it. A
 * union takes the next type then. */
ly_bool
cam_needs_instance(const struct lysc_type *type)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    const struct lysc_type_leafref *type_l;
    LY_ARRAY_COUNT_TYPE u;

    switch (type->basetype) {
    case LY_TYPE_LEAFREF:
        /* no value has the type if an annotation has no target for it */
        type_l = (const struct lysc_type_leafref *)type;
        return type_l->realtype && (type_l->require_instance || cam_needs_instance(type_l->realtype));
    case LY_TYPE_INST:
        return ((const struct lysc_type_instanceid *)type)->require_instance;
    case LY_TYPE_UNION:
        LY_ARRAY_FOR(type_u->types, u) {
            if (cam_needs_instance(type_u->types[u])) {
                return 1;
            }
        }
        return 0;
    default:
        return 0;
    }
}

/* Whether validation can give a value of the type another text. The type of a value
 * in a union depends on the nodes that exist, a leafref has the value of its target,
 * and a path has the keys of its target. */
ly_bool
cam_can_change(const struct lysc_type *type)
{
    const struct lysc_type_leafref *type_l = (const struct lysc_type_leafref *)type;

    if (type->basetype == LY_TYPE_LEAFREF) {
        return type_l->realtype && cam_can_change(type_l->realtype);
    }
    return ((type->basetype == LY_TYPE_UNION) || (type->basetype == LY_TYPE_INST)) && cam_needs_instance(type);
}

/* Whether validation cannot give the value another type of a union, also after
 * other nodes have changed. It takes the first type that accepts the value. */
ly_bool
cam_keeps_type(const struct lysc_type *type, struct lyd_value *value)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    const struct lysc_type *member;
    uint32_t i, round;

    if (type->basetype == LY_TYPE_LEAFREF) {
        return !((const struct lysc_type_leafref *)type)->require_instance &&
               cam_keeps_type(((const struct lysc_type_leafref *)type)->realtype, value);
    } else if (type->basetype != LY_TYPE_UNION) {
        return !cam_needs_instance(type);
    }

    for (round = 0; round <= LY_ARRAY_COUNT(type_u->types); ++round) {
        if (!cam_union_try(type_u, value->subvalue, round, &i)) {
            continue;
        }
        member = type_u->types[i];
        LY_CHECK_RET(cam_needs_instance(member), 0);
        if (member->basetype == LY_TYPE_LEAFREF) {
            member = ((const struct lysc_type_leafref *)member)->realtype;
        }
        if (member == value->subvalue->value.realtype) {
            return 1;
        }
    }
    return 0;
}

/* What enum-value(), bit-is-set(), derived-from() and derived-from-or-self() read. */
struct cam_read {
    const char *bit;                    /* name of a bit */
    const struct lysc_ident *base;      /* identity from which another one is derived */
    ly_bool self;                       /* or that is the same one */
    long double number;                 /* the number of an enum, or 1 if the test is true */
};

static LY_ERR cam_read_node(const struct lyxp_set *set, const struct lyxp_set *arg, uint32_t index, uint32_t options,
        struct cam_read *read);

/**
 * @brief Cast nodes recursively to one string @p str.
]=])
# The value of a union was read as a reference whatever its type, which crashed.
# Targets were returned in reverse, even if the expression must not see them. A
# target that does not exist is no error, only a type can require it.
replace_range([=[
/**
 * @brief Executes deref function on specific type and value.]=]
              [=[
/**
 * @brief Execute the YANG 1.1 deref(node-set) function. Returns LYXP_SET_NODE_SET with either]=] [=[
static LY_ERR
cam_add_target(struct lyxp_set *set, struct lyd_node *node, uint32_t options)
{
    LY_ERR rc = moveto_node_check(node, LYXP_NODE_ELEM, set, NULL, 0, NULL, LYXP_AXIS_DESCENDANT, options);

    if (!rc) {
        set_insert_node(set, node, 0, LYXP_NODE_ELEM, set->used);
    }
    return (rc == LY_EINCOMPLETE) ? rc : LY_SUCCESS;
}

static void
cam_read_value(struct cam_read *read, struct lyd_value *value)
{
    const struct lyd_value_bits *bits;
    LY_ARRAY_COUNT_TYPE u;

    value = cam_union_value(value);
    if (read->base) {
        if (value->realtype->basetype == LY_TYPE_IDENT) {
            read->number = (read->self && (read->base == value->ident)) ||
                    !lyplg_type_identity_isderived(read->base, value->ident);
        }
    } else if (!read->bit && (value->realtype->basetype == LY_TYPE_ENUM)) {
        read->number = value->enum_item->value;
    } else if (read->bit && (value->realtype->basetype == LY_TYPE_BITS)) {
        LYD_VALUE_GET(value, bits);
        LY_ARRAY_FOR(bits->items, u) {
            if (!strcmp(bits->items[u]->name, read->bit)) {
                read->number = 1;
            }
        }
    }
}

/* Add the targets of a reference. Of the members of a union, only the first one
 * that accepts the value counts, and @p found is set for it. If @p read is set,
 * it gets the content of a value of that member. A target can have a union type,
 * too, and its value depends on other nodes then. Wait for their conditions. */
static LY_ERR
cam_deref(struct lyxp_set *set, const struct lyd_node *node, const struct lysc_type *type, struct lyd_value *value,
        uint32_t options, ly_bool *found, struct cam_read *read)
{
    LY_ERR rc = LY_SUCCESS;
    const struct lysc_type_leafref *lref = (const struct lysc_type_leafref *)type;
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    struct ly_set *targets = NULL;
    const struct lyd_node *root;
    struct lyd_node *target;
    struct lyd_value member, *used;
    char *errmsg = NULL;
    uint32_t i, index, round, first = set->used;
    ly_bool inner = 0;

    if (read && cam_keeps_type(type, value)) {
        /* nothing depends on other nodes */
        *found = 1;
        cam_read_value(read, value);
        return LY_SUCCESS;
    }

    if (type->basetype == LY_TYPE_LEAFREF) {
        cam_met_pending = 0;
        rc = cam_resolve_leafref(lref, node, value, set->tree, &targets, &errmsg, set, options & LYXP_IGNORE_WHEN, 0);
        rc = (cam_met_pending && !(options & LYXP_IGNORE_WHEN)) ? LY_EINCOMPLETE : rc;
        for (i = 0; !rc && targets && (i < targets->count); ++i) {
            rc = cam_add_target(set, targets->dnodes[i], options);
        }
        rc = (rc == LY_ENOTFOUND) ? LY_SUCCESS : rc;
        *found = (set->used > first) || !lref->require_instance;
        if (!rc && read && (set->used > first) && (value->realtype->basetype == LY_TYPE_UNION)) {
            /* the target has the same value and knows its own type */
            target = set->val.nodes[first].node;
            rc = cam_deref(set, target, ((struct lysc_node_leaf *)target->schema)->type,
                    &((struct lyd_node_term *)target)->value, options, &inner, read);
        }
        if (!rc && read && *found && !inner) {
            cam_read_value(read, value);
        }
        ly_set_free(targets, NULL);
        free(errmsg);
        return rc;
    } else if (type->basetype != LY_TYPE_UNION) {
        if (type->basetype == LY_TYPE_INST) {
            cam_met_pending = 0;
            root = cam_top_in_anydata(node);
            cam_follows_path = 1;
            rc = ly_path_eval(value->target, root->parent ? root : set->tree, NULL, &target);
            cam_follows_path = 0;
            LY_CHECK_RET(cam_met_pending && !(options & LYXP_IGNORE_WHEN), LY_EINCOMPLETE);
            rc = rc ? LY_SUCCESS : cam_add_target(set, target, options);
        }
        *found = (type->basetype != LY_TYPE_INST) || (set->used > first) ||
                !((const struct lysc_type_instanceid *)type)->require_instance;
        if (read) {
            cam_read_value(read, value);
        }
        return rc;
    }

    /* the stored type is only a guess until the value has been validated */
    used = &value->subvalue->value;
    for (round = 0; round <= LY_ARRAY_COUNT(type_u->types); ++round) {
        if (!cam_union_try(type_u, value->subvalue, round, &index)) {
            continue;
        }
        type = type_u->types[index];
        lref = (const struct lysc_type_leafref *)type;
        if (((type->basetype == LY_TYPE_LEAFREF) ? lref->realtype : type) == used->realtype) {
            rc = cam_deref(set, node, type, used, options, found, read);
        } else {
            rc = cam_union_member(LYD_CTX(node), type_u, index, value->subvalue, &member);
            if (rc == LY_EMEM) {
                return rc;
            } else if (rc) {
                rc = LY_SUCCESS;
                continue;
            }
            rc = cam_deref(set, node, type, &member, options, found, read);
            LYSC_GET_TYPE_PLG(member.realtype->plugin_ref)->free(LYD_CTX(node), &member);
        }
        if (rc || *found) {
            break;
        }
    }
    return rc;
}

static LY_ERR
cam_read_node(const struct lyxp_set *set, const struct lyxp_set *arg, uint32_t index, uint32_t options,
        struct cam_read *read)
{
    const struct lyd_node *node;
    const struct lysc_type *type;
    struct lyd_value *value = cam_node_value(set, arg, index, &node, &type);
    struct lyxp_set targets;
    ly_bool found = 0;
    LY_ERR rc = LY_SUCCESS;

    if (value && (value->realtype->basetype == LY_TYPE_UNION)) {
        set_init(&targets, set);
        rc = cam_deref(&targets, node, type, value, options, &found, read);
        lyxp_set_free_content(&targets);
    }
    if (value && !rc && !found) {
        cam_read_value(read, value);
    }
    return rc;
}
]=])
# These functions read the stored value of a leaf without casting it.
replace_once([=[
    struct lyd_node_term *leaf;
    struct lysc_node_leaf *sleaf;
    struct lyd_value_bits *bits;
    struct lyd_value *val;
    LY_ERR rc = LY_SUCCESS;
    LY_ARRAY_COUNT_TYPE u;
]=] [=[
    struct lysc_node_leaf *sleaf;
    struct cam_read read = {0};
    LY_ERR rc = LY_SUCCESS;
]=])
replace_once([=[
    set_fill_boolean(set, 0);
    if (args[0]->used && (args[0]->val.nodes[0].node->schema->nodetype & LYD_NODE_TERM)) {
        leaf = (struct lyd_node_term *)args[0]->val.nodes[0].node;
        val = &leaf->value;
        if (val->realtype->basetype == LY_TYPE_UNION) {
            val = &val->subvalue->value;
        }
        if (val->realtype->basetype == LY_TYPE_BITS) {
            LYD_VALUE_GET(val, bits);
            LY_ARRAY_FOR(bits->items, u) {
                if (!strcmp(bits->items[u]->name, args[1]->val.str)) {
                    set_fill_boolean(set, 1);
                    break;
                }
            }
        }
    }

]=] [=[
    read.bit = args[1]->val.str;
    LY_CHECK_RET(cam_read_node(set, args[0], 0, options, &read));
    set_fill_boolean(set, read.number ? 1 : 0);

]=])
replace_once([=[
xpath_deref(struct lyxp_set **args, uint32_t UNUSED(arg_count), struct lyxp_set *set, uint32_t options)
{
    struct lyd_node_term *leaf;
]=] [=[
xpath_deref(struct lyxp_set **args, uint32_t UNUSED(arg_count), struct lyxp_set *set, uint32_t options)
{
    const struct lyd_node *node;
    const struct lysc_type *type;
    struct lyd_value *value;
    ly_bool found;
]=])
replace_once([=[
    if (args[0]->used) {
        leaf = (struct lyd_node_term *)args[0]->val.nodes[0].node;
        sleaf = (struct lysc_node_leaf *)leaf->schema;
        ret = xpath_deref_type(leaf, sleaf, &leaf->value, sleaf->type, 1, set);
    }
]=] [=[
    if ((value = cam_node_value(set, args[0], 0, &node, &type))) {
        ret = cam_deref(set, node, type, value, options, &found, NULL);
    }
]=])
replace_once([=[
xpath_enum_value(struct lyxp_set **args, uint32_t UNUSED(arg_count), struct lyxp_set *set, uint32_t options)
{
    struct lyd_node_term *leaf;
]=] [=[
xpath_enum_value(struct lyxp_set **args, uint32_t UNUSED(arg_count), struct lyxp_set *set, uint32_t options)
{
    struct cam_read read = {.number = NAN};
]=])
replace_once([=[
    set_fill_number(set, NAN);
    if (args[0]->used) {
        leaf = (struct lyd_node_term *)args[0]->val.nodes[0].node;
        sleaf = (struct lysc_node_leaf *)leaf->schema;
        if ((sleaf->nodetype & (LYS_LEAF | LYS_LEAFLIST)) && (sleaf->type->basetype == LY_TYPE_ENUM)) {
            set_fill_number(set, leaf->value.enum_item->value);
        }
    }

]=] [=[
    LY_CHECK_RET(cam_read_node(set, args[0], 0, options, &read));
    set_fill_number(set, read.number);

]=])
replace_once([=[
    struct lyd_node_term *leaf;
    struct lysc_node_leaf *sleaf;
    struct lyd_meta *meta;
    struct lyd_value *val;
    const struct lys_module *mod;
]=] [=[
    struct lysc_node_leaf *sleaf;
    struct cam_read read = {.self = self_match};
    const struct lys_module *mod;
]=])
replace_once([=[
    const char *id_name;
    struct lysc_ident *id;
    LY_ERR rc = LY_SUCCESS;
]=] [=[
    const char *id_name;
    LY_ERR rc = LY_SUCCESS;
]=])
replace_range([=[
    id = &mod->identities[u];

    set_fill_boolean(set, 0);
]=] [=[
/**
 * @brief Execute the YANG 1.1 derived-from(node-set, string) function. Returns LYXP_SET_BOOLEAN depending
]=] [=[
    read.base = &mod->identities[u];

    for (i = 0; (i < args[0]->used) && !read.number; ++i) {
        LY_CHECK_RET(cam_read_node(set, args[0], i, options, &read));
    }
    set_fill_boolean(set, read.number ? 1 : 0);
    return LY_SUCCESS;
}

]=])
replace_once("            if (!set->val.nodes[i].node->schema || (set->val.nodes[i].node->schema->nodetype & (LYS_LEAF | LYS_LEAFLIST))) {"
             "            if (!cam_when_hides(set, set->val.nodes[i].node) && (!set->val.nodes[i].node->schema ||
                    (set->val.nodes[i].node->schema->nodetype & (LYS_LEAF | LYS_LEAFLIST)))) {")

# Descendant, following and preceding axes can also bypass a conditional
# parent without selecting it. Stop at an ancestor shared with the context.
# Removing that ancestor removes the context as well.
replace_once([=[
        const char *node_name, uint32_t node_name_len, const struct lys_module *moveto_mod, uint32_t options)
]=] [=[
        const char *node_name, uint32_t node_name_len, const struct lys_module *moveto_mod, enum lyxp_axis axis,
        uint32_t options)
]=])
replace_once("moveto_node_check(iter, iter_type, set, ncname, ncname_len, moveto_mod, options);"
             "moveto_node_check(iter, iter_type, set, ncname, ncname_len, moveto_mod, axis, options);")
replace_once("moveto_node_check(elem, LYXP_NODE_ELEM, set, ncname, ncname_len, moveto_mod, options);"
             "moveto_node_check(elem, LYXP_NODE_ELEM, set, ncname, ncname_len, moveto_mod, LYXP_AXIS_DESCENDANT, options);")
replace_once([=[
    if (!(options & LYXP_IGNORE_WHEN) && lysc_has_when(schema) && !(node->flags & LYD_WHEN_TRUE) &&
            (node != set->cur_node)) {
        return LY_EINCOMPLETE;
    }
]=] [=[
    if (set->when ? cam_is_hidden(node) : (node->flags & CAM_HIDDEN)) {
        return LY_ENOT;
    }
    if (node != set->when_node) {
        ly_bool pending = cam_when_pending(node);

        if (cam_when_hides(set, node)) {
            return LY_ENOT;
        }
        if ((axis == LYXP_AXIS_DESCENDANT) || (axis == LYXP_AXIS_DESCENDANT_OR_SELF) ||
                (axis == LYXP_AXIS_FOLLOWING) || (axis == LYXP_AXIS_PRECEDING)) {
            for (const struct lyd_node *p = node->parent; p && !cam_contains(p, set->when_node); p = p->parent) {
                if (!p->schema) {
                    continue;
                }
                if (cam_when_hides(set, p)) {
                    return LY_ENOT;
                }
                pending |= cam_when_pending(p);
            }
        }
        if (pending && !(options & LYXP_IGNORE_WHEN)) {
            return LY_EINCOMPLETE;
        }
        cam_met_pending |= pending;
    }
]=])
# Named child steps find a single instance by hash. Apply the same rules,
# including visibility of the context node. A dummy has no key or value, so
# it cannot match a predicate (inst).
# The hash of a list entry depends on the type of a union that a key has. In
# JSON, quotes decide which one it is, so look for each of them. The hash only
# selects candidates. An entry matches if the comparison without the hash finds
# it equal, so both ways to evaluate a predicate give the same result.
replace_once([=[
/**
 * @brief Move context @p set to child nodes using hashes.]=] [=[
/* The type that a leaf has the values of. */
static const struct lysc_type *
cam_real_type(const struct lysc_node *leaf)
{
    const struct lysc_type *type = ((const struct lysc_node_leaf *)leaf)->type;

    return (type->basetype == LY_TYPE_LEAFREF) ? ((const struct lysc_type_leafref *)type)->realtype : type;
}

/* No entry matches a predicate. The functions that compile it never return this
 * code themselves. */
#define CAM_NO_ENTRY LY_EDENIED

/* What a key is equal to. A literal is converted to the type of the value that
 * it is compared with, the text of a node is compared as it is. In a constraint, that
 * of an identity has a prefix of the module with the expression. */
struct cam_key {
    const struct lysc_node *schema;
    enum {CAM_TEXT, CAM_PREFIXED, CAM_LITERAL, CAM_NUMBER} kind;
    char **texts;           /* sorted, for a number the only text that is equal to it, if there is one */
    uint32_t count;
    long double number;
};

/* Predicates on all the keys of a list, or on the value of a leaf-list. */
struct cam_search {
    struct cam_key *keys;
    uint32_t count;
    uint32_t *hashes;       /* the hashes that a matching entry can have */
    uint32_t used;
    uint32_t tries;         /* how many values were stored to get the hashes */
    ly_bool compare_all;    /* a matching entry can have another hash */
    LY_VALUE_FORMAT format; /* format of the literals */
    void *prefix_data;
};

/* limits of a search, there is a hash for each combination of texts and types */
#define CAM_MAX_HASHES 64
#define CAM_MAX_TRIES 1024
#define CAM_MAX_DEPTH 4

static void
cam_free_key(struct cam_key *key)
{
    uint32_t i;

    for (i = 0; i < key->count; ++i) {
        free(key->texts[i]);
    }
    free(key->texts);
}

static void
cam_free_search(struct cam_search *search)
{
    uint32_t i;

    for (i = 0; i < search->count; ++i) {
        cam_free_key(&search->keys[i]);
    }
    free(search->keys);
    free(search->hashes);
}

/* Get the only text that a key equal to the number can have, if there is one. */
static LY_ERR
cam_number_text(const struct lysc_type *type, long double num, char **str)
{
    long double limit = 1e15L;
    uint32_t digits = 0, i;
    char text[64];

    if (isnan(num)) {
        return CAM_NO_ENTRY;
    } else if (type->basetype == LY_TYPE_DEC64) {
        digits = ((const struct lysc_type_dec *)type)->fraction_digits;
    } else if (((type->basetype < LY_TYPE_UINT8) || (type->basetype > LY_TYPE_UINT64)) && (type->basetype < LY_TYPE_INT8)) {
        /* "1" and "01" are equal */
        return LY_SUCCESS;
    }
    for (i = 0; i < digits; ++i) {
        limit /= 10;
    }
    if (!(fabsl(num) < limit)) {
        /* several keys can be the same number */
        return LY_SUCCESS;
    }

    /* a negative zero has no sign */
    sprintf(text, "%.*Lf", (int)digits, num ? num : 0.0L);
    if (cast_string_to_number(text) != num) {
        return CAM_NO_ENTRY;
    }
    *str = strdup(text);
    return *str ? LY_SUCCESS : LY_EMEM;
}

static int
cam_compare_texts(const void *text1, const void *text2)
{
    return strcmp(*(char * const *)text1, *(char * const *)text2);
}

/* Get the different texts of the nodes in a set. */
static LY_ERR
cam_get_texts(struct cam_key *key, const struct lyxp_set *nodes)
{
    struct lyxp_set item = {0};
    uint32_t i, last = 0;
    LY_ERR rc;

    key->texts = calloc(nodes->used, sizeof *key->texts);
    LY_CHECK_RET(!key->texts, LY_EMEM);
    for (i = 0; i < nodes->used; ++i) {
        rc = set_comp_cast(&item, nodes, LYXP_SET_STRING, i, 1);
        if (!rc) {
            key->texts[key->count++] = item.val.str;
            item.val.str = NULL;
        }
        lyxp_set_free_content(&item);
        LY_CHECK_RET(rc);
    }

    qsort(key->texts, key->count, sizeof *key->texts, cam_compare_texts);
    for (i = 1; i < key->count; ++i) {
        if (strcmp(key->texts[last], key->texts[i])) {
            key->texts[++last] = key->texts[i];
        } else {
            free(key->texts[i]);
        }
    }
    key->count = last + 1;
    return LY_SUCCESS;
}

/* Add the equality of a key and @p value. LY_ENOT is returned if every entry is
 * equal to it. */
static LY_ERR
cam_add_key(struct cam_search *search, const struct lysc_node *schema, struct lyxp_set *value)
{
    struct cam_key *key, new = {.schema = schema};
    char *text = NULL;
    LY_ERR rc = LY_SUCCESS;

    switch (value->type) {
    case LYXP_SET_NODE_SET:
        LY_CHECK_RET(!value->used, CAM_NO_ENTRY);
        new.kind = (value->format == LY_VALUE_SCHEMA_RESOLVED) ? CAM_PREFIXED : CAM_TEXT;
        LY_CHECK_GOTO(rc = cam_get_texts(&new, value), cleanup);
        break;
    case LYXP_SET_STRING:
        new.kind = (value->format != LY_VALUE_CANON) ? CAM_LITERAL : value->prefix_data ? CAM_PREFIXED : CAM_TEXT;
        text = value->val.str;
        value->val.str = NULL;
        break;
    case LYXP_SET_NUMBER:
        new.kind = CAM_NUMBER;
        new.number = value->val.num;
        LY_CHECK_RET(cam_number_text(cam_real_type(schema), new.number, &text));
        break;
    case LYXP_SET_BOOLEAN:
        /* every entry has a key, and a node is true */
        return value->val.bln ? LY_ENOT : CAM_NO_ENTRY;
    default:
        return LY_ENOT;
    }
    if (text) {
        new.texts = malloc(sizeof *new.texts);
        LY_CHECK_ERR_GOTO(!new.texts, free(text); rc = LY_EMEM, cleanup);
        new.texts[new.count++] = text;
    }

    key = realloc(search->keys, (search->count + 1) * sizeof *key);
    LY_CHECK_ERR_GOTO(!key, rc = LY_EMEM, cleanup);
    search->keys = key;
    key[search->count++] = new;
    return LY_SUCCESS;

cleanup:
    cam_free_key(&new);
    return rc;
}

/* Whether a value was stored with the names or prefixes of modules. */
static ly_bool
cam_names_modules(const struct lysc_type *type)
{
    const char *id;

    if (type->basetype == LY_TYPE_STRING) {
        /* types of strings for XPath expressions and instance identifiers */
        id = LYSC_GET_TYPE_PLG(type->plugin_ref)->id;
        return strstr(id, "xpath") || strstr(id, "instance-identifier");
    }
    return (type->basetype == LY_TYPE_IDENT) || (type->basetype == LY_TYPE_INST);
}

/* Whether a text that the type rejects can be the canonical form of a value. It
 * can violate a restriction that the original text satisfied. */
static ly_bool
cam_rejects_canonical(const struct lysc_node *schema, const struct lysc_type *type, const char *text)
{
    const struct ly_ctx *ctx = schema->module->ctx;
    struct lyplg_type *type_plg = LYSC_GET_TYPE_PLG(type->plugin_ref);
    struct lysc_type_str plain;
    struct lyd_value value = {0};
    struct ly_err_item *err = NULL;
    const void *code;
    LY_ERR rc;

    if ((type->basetype != LY_TYPE_STRING) || cam_exact_text(type)) {
        return 0;
    }
    plain = *(const struct lysc_type_str *)type;
    if (!plain.patterns && !plain.length) {
        return 0;
    } else if (!plain.patterns || cam_names_modules(type)) {
        return 1;
    }

    /* the first pattern is the one of the typedef that defines the canonical
     * form, and its functions can rely on it */
    if (ly_ctx_shared_data_pattern_get(ctx, plain.patterns[0]->expr, plain.patterns[0]->format, &code)) {
        return 1;
    }
    rc = ly_pat_match(code, NULL, plain.patterns[0]->format, text, strlen(text), &err);
    ly_err_free(err);
    LY_CHECK_RET(rc, rc != LY_ENOT);

    plain.patterns = NULL;
    plain.length = NULL;
    err = NULL;
    rc = type_plg->store(ctx, (struct lysc_type *)&plain, text, strlen(text) * 8, 0, LY_VALUE_JSON, NULL,
            LYD_HINT_DATA, schema, &value, NULL, &err);
    ly_err_free(err);
    if (!rc) {
        type_plg->free(ctx, &value);
    }
    return !rc || (rc == LY_EMEM);
}

static LY_ERR cam_add_key_hashes(struct cam_search *search, uint32_t u, uint32_t hash);

/* Add the hashes of the entries whose key number @p u has the @p text and the
 * @p type, or one of the types of a union. @p hash includes the keys before it.
 * The LYB form of a union value starts with the number of its type in one byte.
 * @p index has them for the @p depth unions around the type. Only identities are
 * added if the text is @p prefixed. LY_ENOT is returned if an entry that matches
 * can have another hash. */
static LY_ERR
cam_add_hashes(struct cam_search *search, uint32_t u, uint32_t hash, const char *text, ly_bool prefixed,
        const struct lysc_type *type, const char *index, uint32_t depth)
{
    const struct cam_key *key = &search->keys[u];
    const struct lysc_type_union *type_u;
    struct lyplg_type *type_plg;
    struct lyd_value value = {0};
    struct ly_err_item *err = NULL;
    char indices[CAM_MAX_DEPTH], *form;
    uint32_t *hashes, i;
    uint64_t bits;
    ly_bool dynamic = 0;
    const void *data;
    LY_VALUE_FORMAT format = LY_VALUE_JSON;
    LY_ERR rc;

    if (depth) {
        memcpy(indices, index, depth);
    }
    if (type->basetype == LY_TYPE_LEAFREF) {
        type = ((const struct lysc_type_leafref *)type)->realtype;
    }
    if (type->basetype == LY_TYPE_UNION) {
        type_u = (const struct lysc_type_union *)type;
        LY_CHECK_RET(depth == CAM_MAX_DEPTH, LY_ENOT);
        LY_ARRAY_FOR(type_u->types, i) {
            indices[depth] = (char)i;
            LY_CHECK_RET(cam_add_hashes(search, u, hash, text, prefixed, type_u->types[i], indices, depth + 1));
        }
        return LY_SUCCESS;
    }

    LY_CHECK_RET(prefixed && (type->basetype != LY_TYPE_IDENT), LY_SUCCESS);

    /* a literal that is not valid is compared as it is */
    LY_CHECK_RET(++search->tries > CAM_MAX_TRIES, LY_ENOT);
    if (prefixed || (key->kind == CAM_LITERAL)) {
        format = search->format;
    }
    type_plg = LYSC_GET_TYPE_PLG(type->plugin_ref);
    rc = type_plg->store(key->schema->module->ctx, type, text, strlen(text) * 8, 0,
            format, (format != LY_VALUE_JSON) ? search->prefix_data : NULL, LYD_HINT_DATA, key->schema, &value, NULL, &err);
    ly_err_free(err);
    if (rc && (rc != LY_EINCOMPLETE) && (rc != LY_EMEM) && (format != LY_VALUE_JSON)) {
        memset(&value, 0, sizeof value);
        err = NULL;
        rc = type_plg->store(key->schema->module->ctx, type, text, strlen(text) * 8, 0, LY_VALUE_JSON, NULL,
                LYD_HINT_DATA, key->schema, &value, NULL, &err);
        ly_err_free(err);
    }
    if (rc == LY_EMEM) {
        return rc;
    } else if (rc && (rc != LY_EINCOMPLETE)) {
        /* no entry has this type, unless its canonical form is not valid */
        return cam_rejects_canonical(key->schema, type, text) ? LY_ENOT : LY_SUCCESS;
    }

    /* the same data as in lyd_hash() */
    rc = LY_EMEM;
    data = type_plg->print(NULL, &value, LY_VALUE_LYB, NULL, &dynamic, &bits);
    LY_CHECK_GOTO(!data, cleanup);
    form = malloc(depth + LYPLG_BITS2BYTES(bits) + 1);
    LY_CHECK_GOTO(!form, cleanup);
    memcpy(form, indices, depth);
    memcpy(form + depth, data, LYPLG_BITS2BYTES(bits));
    hash = lyht_hash_multi(hash, form, depth + LYPLG_BITS2BYTES(bits));
    free(form);

    if (u + 1 < search->count) {
        rc = cam_add_key_hashes(search, u + 1, hash);
        goto cleanup;
    }
    hash = lyht_hash_multi(hash, NULL, 0);
    for (i = 0; (i < search->used) && (search->hashes[i] != hash); ++i) {}
    if (i == CAM_MAX_HASHES) {
        rc = LY_ENOT;
        goto cleanup;
    } else if (i == search->used) {
        hashes = realloc(search->hashes, (i + 1) * sizeof *hashes);
        LY_CHECK_GOTO(!hashes, cleanup);
        search->hashes = hashes;
        search->hashes[search->used++] = hash;
    }
    rc = LY_SUCCESS;

cleanup:
    if (dynamic) {
        free((void *)data);
    }
    type_plg->free(key->schema->module->ctx, &value);
    return rc;
}

/* Add the hashes of the entries that match from the key number @p u on. */
static LY_ERR
cam_add_key_hashes(struct cam_search *search, uint32_t u, uint32_t hash)
{
    const struct cam_key *key = &search->keys[u];
    uint32_t i;

    LY_CHECK_RET(!key->count, LY_ENOT);
    for (i = 0; i < key->count; ++i) {
        if ((key->kind == CAM_PREFIXED) && strchr(key->texts[i], ':')) {
            LY_CHECK_RET(cam_add_hashes(search, u, hash, key->texts[i], 1, cam_real_type(key->schema), NULL, 0));
        }
        /* a module without a prefix has its name in the text */
        LY_CHECK_RET(cam_add_hashes(search, u, hash, key->texts[i], 0, cam_real_type(key->schema), NULL, 0));
    }
    return LY_SUCCESS;
}

static LY_ERR
cam_start_search(struct cam_search *search, const struct lysc_node *schema, const struct lyxp_set *set)
{
    uint32_t hash;
    LY_ERR rc;

    search->format = set->format;
    search->prefix_data = set->prefix_data;
    hash = lyht_hash_multi(0, schema->module->name, strlen(schema->module->name));
    hash = lyht_hash_multi(hash, schema->name, strlen(schema->name));
    rc = cam_add_key_hashes(search, 0, hash);
    if (rc == LY_ENOT) {
        search->compare_all = 1;
        return LY_SUCCESS;
    }
    LY_CHECK_RET(rc);
    return search->used ? LY_SUCCESS : CAM_NO_ENTRY;
}

/* Add @p entry if all its keys are equal to the ones of the search. */
static LY_ERR
cam_match_entry(const struct cam_search *search, const struct lysc_node *schema, struct lyd_node *entry,
        struct ly_set *entries)
{
    struct lyxp_set_node item = {.type = LYXP_NODE_ELEM};
    const struct lyxp_set empty = {.type = LYXP_SET_STRING, .ctx = (struct ly_ctx *)LYD_CTX(entry), .format = search->format,
        .prefix_data = search->prefix_data};
    struct lyxp_set text;
    const struct cam_key *key;
    const char *value;
    char *prefixed;
    ly_bool equal;
    uint32_t i;
    LY_ERR rc;

    if (!lyd_compare_schema_equal(entry->schema, schema, 1)) {
        return LY_SUCCESS;
    }
    item.node = (schema->nodetype == LYS_LIST) ? lyd_child(entry) : entry;
    for (i = 0; i < search->count; ++i, item.node = item.node->next) {
        key = &search->keys[i];
        if (!item.node || !item.node->schema || strcmp(item.node->schema->name, key->schema->name)) {
            return LY_SUCCESS;
        }
        value = lyd_get_value(item.node);
        LY_CHECK_RET(!value, LY_EMEM);
        if (key->kind == CAM_NUMBER) {
            LY_CHECK_RET(cast_string_to_number(value) != key->number, LY_SUCCESS);
            continue;
        }

        text = empty;
        prefixed = NULL;
        rc = LY_SUCCESS;
        if (key->kind == CAM_LITERAL) {
            text.val.str = strdup(key->texts[0]);
            LY_CHECK_RET(!text.val.str, LY_EMEM);
            rc = set_comp_canonize(&text, &item);
        }
        if (!rc && ((key->kind == CAM_PREFIXED) || ((key->kind == CAM_LITERAL) && (text.format != LY_VALUE_CANON)))) {
            rc = cam_identity_text(&empty, &((struct lyd_node_term *)item.node)->value, &prefixed);
            value = prefixed ? prefixed : value;
        }
        equal = text.val.str ? !strcmp(value, text.val.str) :
                bsearch(&value, key->texts, key->count, sizeof value, cam_compare_texts) != NULL;
        free(prefixed);
        free(text.val.str);
        LY_CHECK_RET(rc);
        if (!equal) {
            return LY_SUCCESS;
        }
    }
    return ly_set_add(entries, entry, 1, NULL);
}

static LY_ERR
cam_find_entries(const struct cam_search *search, const struct lysc_node *schema, const struct lyd_node *siblings,
        struct ly_set *entries)
{
    struct ly_ht *children = NULL;
    struct ly_ht_rec *rec;
    struct lyd_node *node;
    uint32_t i, rec_idx;

    node = siblings ? lyd_first_sibling(siblings) : NULL;
    if (!search->compare_all && node && node->parent && node->parent->schema) {
        children = ((struct lyd_node_inner *)node->parent)->children_ht;
    }
    if (!children) {
        for ( ; node; node = node->next) {
            for (i = 0; !search->compare_all && (i < search->used) && (node->hash != search->hashes[i]); ++i) {}
            if (node->schema && (search->compare_all || (i < search->used))) {
                LY_CHECK_RET(cam_match_entry(search, schema, node, entries));
            }
        }
        return LY_SUCCESS;
    }

    for (i = 0; i < search->used; ++i) {
        LYHT_ITER_HLIST_RECS(children, search->hashes[i] & (children->size - 1), rec_idx, rec) {
            if (rec->hash == search->hashes[i]) {
                LY_CHECK_RET(cam_match_entry(search, schema, *(struct lyd_node **)rec->val, entries));
            }
        }
    }
    return LY_SUCCESS;
}

ly_bool
cam_type_names_modules(const struct lysc_type *type)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    LY_ARRAY_COUNT_TYPE u;

    if (type->basetype == LY_TYPE_LEAFREF) {
        type = ((const struct lysc_type_leafref *)type)->realtype;
        return type && cam_type_names_modules(type);
    }
    if (type->basetype == LY_TYPE_UNION) {
        LY_ARRAY_FOR(type_u->types, u) {
            LY_CHECK_RET(cam_type_names_modules(type_u->types[u]), 1);
        }
        return 0;
    }
    return cam_names_modules(type);
}

/* The nodes that identify an entry are its first children, or the entry of a leaf-list. */
static const struct lyd_node *
cam_first_key(const struct lyd_node *entry)
{
    return (entry->schema->nodetype == LYS_LIST) ? lyd_child(entry) : entry;
}

static const struct lyd_node *
cam_next_key(const struct lyd_node *key)
{
    key = lysc_is_key(key->schema) ? key->next : NULL;
    return (key && key->schema && lysc_is_key(key->schema)) ? key : NULL;
}

/* Add what a key of the wanted entry can be equal to, which is the text that it has
 * as each of its types. */
static LY_ERR
cam_add_wanted(struct cam_search *search, const struct lyd_node *wanted, const struct lyd_node *tree)
{
    const struct ly_ctx *ctx = LYD_CTX(wanted);
    struct ly_set texts = {0};
    struct cam_key *key;
    uint32_t i;
    LY_ERR rc;

    LY_CHECK_GOTO(rc = cam_add_readings(ctx, &((const struct lyd_node_term *)wanted)->value, tree, &texts), cleanup);
    rc = LY_EMEM;
    key = realloc(search->keys, (search->count + 1) * sizeof *key);
    LY_CHECK_GOTO(!key, cleanup);
    search->keys = key;
    key += search->count;
    memset(key, 0, sizeof *key);
    key->schema = wanted->schema;
    key->kind = CAM_TEXT;
    key->texts = calloc(texts.count, sizeof *key->texts);
    LY_CHECK_GOTO(!key->texts, cleanup);
    ++search->count;
    for (i = 0; i < texts.count; ++i) {
        key->texts[i] = strdup(texts.objs[i]);
        LY_CHECK_GOTO(!key->texts[i], cleanup);
        ++key->count;
    }
    qsort(key->texts, key->count, sizeof *key->texts, cam_compare_texts);
    rc = LY_SUCCESS;

cleanup:
    for (i = 0; i < texts.count; ++i) {
        lydict_remove(ctx, texts.objs[i]);
    }
    ly_set_erase(&texts, NULL);
    return rc;
}

static LY_ERR cam_same_path_keys(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2,
        ly_bool *same);

/* Whether two values are surely the same, whatever their type becomes: each type of a union
 * reads the same from both. They can differ in the text, in the meaning of its prefixes and
 * in the JSON type. LYB data only has the value of one type. */
LY_ERR
cam_same_readings(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2, ly_bool *same)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)value1->realtype;
    struct lyd_value member1, member2;
    LY_ARRAY_COUNT_TYPE u;
    LY_ERR rc1, rc2, rc = LY_SUCCESS;

    if ((type_u->basetype != LY_TYPE_UNION) || (value1->realtype != value2->realtype) ||
            (value1->subvalue->format == LY_VALUE_LYB) || (value2->subvalue->format == LY_VALUE_LYB)) {
        *same = !strcmp(lyd_value_get_canonical(ctx, value1), lyd_value_get_canonical(ctx, value2));
        return *same ? cam_same_path_keys(ctx, value1, value2, same) : LY_SUCCESS;
    }

    *same = 1;
    for (u = 0; !rc && *same && (u < LY_ARRAY_COUNT(type_u->types)); ++u) {
        rc1 = cam_union_member(ctx, type_u, u, value1->subvalue, &member1);
        rc2 = cam_union_member(ctx, type_u, u, value2->subvalue, &member2);
        if ((rc1 == LY_EMEM) || (rc2 == LY_EMEM)) {
            rc = LY_EMEM;
        } else if (!rc1 && !rc2) {
            rc = cam_same_readings(ctx, &member1, &member2, same);
        } else {
            *same = rc1 && rc2;
        }
        if (!rc1) {
            LYSC_GET_TYPE_PLG(member1.realtype->plugin_ref)->free(ctx, &member1);
        }
        if (!rc2) {
            LYSC_GET_TYPE_PLG(member2.realtype->plugin_ref)->free(ctx, &member2);
        }
    }
    return rc;
}

/* Whether the same holds for the keys in two paths. Nothing settles them inside anydata, and
 * if a union accepts names and other values, the path does not tell how it was written. */
static LY_ERR
cam_same_path_keys(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2, ly_bool *same)
{
    const struct ly_path *path1, *path2;
    const struct ly_path_predicate *key1, *key2;
    const struct lysc_type *type;
    LY_ARRAY_COUNT_TYPE u, v;

    for ( ; value1->realtype->basetype == LY_TYPE_UNION; value1 = &value1->subvalue->value) {}
    for ( ; value2->realtype->basetype == LY_TYPE_UNION; value2 = &value2->subvalue->value) {}
    *same = 1;
    if ((value1->realtype->basetype != LY_TYPE_INST) || (value2->realtype->basetype != LY_TYPE_INST)) {
        return LY_SUCCESS;
    }
    path1 = value1->target;
    path2 = value2->target;
    *same = (LY_ARRAY_COUNT(path1) == LY_ARRAY_COUNT(path2));
    for (u = 0; *same && (u < LY_ARRAY_COUNT(path1)); ++u) {
        *same = (LY_ARRAY_COUNT(path1[u].predicates) == LY_ARRAY_COUNT(path2[u].predicates));
        for (v = 0; *same && (v < LY_ARRAY_COUNT(path1[u].predicates)); ++v) {
            key1 = &path1[u].predicates[v];
            key2 = &path2[u].predicates[v];
            *same = (key1->type == key2->type);
            if (!*same || ((key1->type != LY_PATH_PREDTYPE_LIST) && (key1->type != LY_PATH_PREDTYPE_LEAFLIST))) {
                continue;
            }
            type = ((const struct lysc_node_leaf *)(key1->key ? key1->key : path1[u].node))->type;
            if (type->basetype == LY_TYPE_LEAFREF) {
                type = ((const struct lysc_type_leafref *)type)->realtype;
            }
            if (((type->basetype == LY_TYPE_UNION) && cam_type_names_modules(type)) || (!key1->typed != !key2->typed)) {
                *same = 0;
            } else if (key1->typed) {
                LY_CHECK_RET(cam_same_readings(ctx, key1->typed, key2->typed, same));
            }
        }
    }
    return LY_SUCCESS;
}

/* Whether a value inside anydata can be given its type: that depends at most on leaves whose
 * type is known, so not on ones with a union or a path, and on no comparison of values. */
static ly_bool
cam_can_settle(const struct lysc_type *type)
{
    const struct lysc_type_leafref *type_l = (const struct lysc_type_leafref *)type;
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    LY_ARRAY_COUNT_TYPE u;

    if (!cam_needs_instance(type)) {
        return 1;
    } else if (type->basetype == LY_TYPE_LEAFREF) {
        return (type_l->realtype->basetype != LY_TYPE_UNION) && (type_l->realtype->basetype != LY_TYPE_INST) &&
               !strchr(type_l->path->expr, '[');
    } else if (type->basetype != LY_TYPE_UNION) {
        return 0;
    }
    LY_ARRAY_FOR(type_u->types, u) {
        LY_CHECK_RET(!cam_can_settle(type_u->types[u]), 0);
    }
    return 1;
}

/* Do the same as cam_compare_wanted for one key inside anydata, where validation has not
 * settled the values. If they are not surely the same, their types can still make them the
 * same, as with +1 and 1. If these types cannot be known, they are different. */
static LY_ERR
cam_compare_unsettled(const struct lyd_value *wanted, const struct lyd_node *key, const struct lyd_node *tree,
        ly_bool *equal)
{
    const struct ly_ctx *ctx = LYD_CTX(key);
    const struct lyd_value *value = &((const struct lyd_node_term *)key)->value;
    struct lyd_value read1, read2;
    ly_bool valid1, valid2 = 0;
    LY_ERR rc;

    LY_CHECK_RET(cam_same_readings(ctx, wanted, value, equal));
    if (*equal || !cam_can_settle(((const struct lysc_node_leaf *)key->schema)->type)) {
        return LY_SUCCESS;
    }
    LY_CHECK_RET(cam_settle_at(wanted, key, tree, &read1, &valid1));
    if (!valid1) {
        return LY_SUCCESS;
    }
    rc = cam_settle_at(value, key, tree, &read2, &valid2);
    if (!rc && valid2) {
        *equal = !LYSC_GET_TYPE_PLG(read2.realtype->plugin_ref)->compare(ctx, &read1, &read2);
        rc = *equal ? cam_same_path_keys(ctx, &read1, &read2, equal) : LY_SUCCESS;
        LYSC_GET_TYPE_PLG(read2.realtype->plugin_ref)->free(ctx, &read2);
    }
    LYSC_GET_TYPE_PLG(read1.realtype->plugin_ref)->free(ctx, &read1);
    return rc;
}

/* Whether the keys of the wanted entry have the same values in the place of the entry. */
static LY_ERR
cam_compare_wanted(const struct lyd_node *wanted, const struct lyd_node *entry, const struct lyd_node *tree,
        ly_bool inside, ly_bool *equal)
{
    const struct lyd_node *key1, *key2;
    const struct lyd_value *value;
    struct lyd_value read;

    *equal = 1;
    for (key1 = cam_first_key(wanted), key2 = cam_first_key(entry); *equal && key1 && key2;
            key1 = cam_next_key(key1), key2 = cam_next_key(key2)) {
        value = &((const struct lyd_node_term *)key2)->value;
        if (inside) {
            LY_CHECK_RET(cam_compare_unsettled(&((const struct lyd_node_term *)key1)->value, key2, tree, equal));
            continue;
        }
        LY_CHECK_RET(cam_read_at(&((const struct lyd_node_term *)key1)->value, key2, tree, &read, equal));
        if (*equal) {
            /* the text of values of two types can be the same */
            *equal = !LYSC_GET_TYPE_PLG(value->realtype->plugin_ref)->compare(LYD_CTX(key2), &read, value);
            LYSC_GET_TYPE_PLG(read.realtype->plugin_ref)->free(LYD_CTX(key2), &read);
        }
    }
    return LY_SUCCESS;
}

/* Find the sibling that a path names with the keys of the wanted entry. If the type of
 * a key in a union depends on other nodes, it can differ from the first one that
 * accepts the text. */
LY_ERR
cam_find_sibling(const struct lyd_node *siblings, const struct lyd_node *wanted, struct lyd_node **match)
{
    struct cam_search search = {0};
    struct lyxp_set format = {.format = LY_VALUE_JSON};
    struct ly_set entries = {0};
    const struct lysc_type *type;
    const struct lyd_node *key, *tree;
    struct lyd_node *node;
    ly_bool inside, changes = 0, equal = 0;
    uint32_t i;
    LY_ERR rc = LY_SUCCESS;

    rc = lyd_find_sibling_first(siblings, wanted, match);
    inside = cam_follows_path && siblings && cam_top_in_anydata(siblings)->parent;
    for (key = cam_first_key(wanted); key; key = cam_next_key(key)) {
        /* the keys in a path can change there even if the path itself cannot */
        type = ((const struct lysc_node_leaf *)key->schema)->type;
        changes |= cam_can_change(type) || (inside && cam_type_names_modules(type));
    }
    if ((rc && (rc != LY_ENOTFOUND)) || !changes || !siblings) {
        return rc;
    }
    tree = siblings;
    if (inside) {
        tree = cam_top_in_anydata(tree);
    } else {
        for ( ; tree->parent; tree = tree->parent) {}
    }
    tree = lyd_first_sibling(tree);
    if (!rc) {
        LY_CHECK_RET(cam_compare_wanted(wanted, *match, tree, inside, &equal));
        LY_CHECK_RET(equal, LY_SUCCESS);
    }

    *match = NULL;
    for (key = cam_first_key(wanted); key; key = cam_next_key(key)) {
        LY_CHECK_GOTO(rc = cam_add_wanted(&search, key, tree), cleanup);
    }
    rc = cam_start_search(&search, wanted->schema, &format);
    LY_CHECK_GOTO(rc && (rc != CAM_NO_ENTRY), cleanup);
    if (!rc) {
        LY_CHECK_GOTO(rc = cam_find_entries(&search, wanted->schema, siblings, &entries), cleanup);
    }
    rc = LY_SUCCESS;
    for (i = 0; !equal && (i < entries.count); ++i) {
        LY_CHECK_GOTO(rc = cam_compare_wanted(wanted, entries.dnodes[i], tree, inside, &equal), cleanup);
        *match = equal ? entries.dnodes[i] : NULL;
    }
    if (!equal && inside) {
        /* the search knows only the text that the keys have now */
        LY_LIST_FOR(lyd_first_sibling(siblings), node) {
            if (node->schema == wanted->schema) {
                LY_CHECK_GOTO(rc = cam_compare_wanted(wanted, node, tree, inside, &equal), cleanup);
                if (equal) {
                    *match = node;
                    break;
                }
            }
        }
    }
    rc = equal ? LY_SUCCESS : LY_ENOTFOUND;

cleanup:
    cam_free_search(&search);
    ly_set_erase(&entries, NULL);
    return rc;
}

/* Whether a search for the values of a predicate finds all nodes that match. It
 * does not see opaque ones. */
static ly_bool
cam_can_search(const struct lyxp_set *set, const struct lysc_node *schema)
{
    const struct lyd_node *node;
    uint32_t i;

    for (i = 0; i < set->used; ++i) {
        if (set->val.nodes[i].type == LYXP_NODE_META) {
            continue;
        }
        node = set->val.nodes[i].node ? lyd_child(set->val.nodes[i].node) : set->tree;
        if (!lyd_find_sibling_opaq_next(node, schema->name, NULL)) {
            return 0;
        }
    }
    return 1;
}

/**
 * @brief Move context @p set to child nodes using hashes.]=])
replace_once([=[
        /* find the node using hashes */
        if (inst) {
            r = lyd_find_sibling_first(siblings, inst, &sub);
        } else {
            r = lyd_find_sibling_val(siblings, scnode, NULL, 0, &sub);
        }
        if (r == LY_ENOTFOUND) {
            /* may still be an opaque node */
            r = lyd_find_sibling_opaq_next(siblings, scnode->name, &sub);
        }
        LY_CHECK_ERR_GOTO(r && (r != LY_ENOTFOUND), ret = r, cleanup);

        /* when check */
        if (!(options & LYXP_IGNORE_WHEN) && sub && lysc_has_when(sub->schema) && !(sub->flags & LYD_WHEN_TRUE)) {
            ret = LY_EINCOMPLETE;
            goto cleanup;
        }

        if (sub) {
            /* pos filled later */
            set_insert_node(&result, sub, 0, LYXP_NODE_ELEM, result.used);
        }
    }

    /* move result to the set */
]=] [=[
        /* find the nodes using hashes */
        ly_set_clean(&entries, NULL);
        if (search) {
            ret = cam_find_entries(search, scnode, siblings, &entries);
        } else if (!lyd_find_sibling_val(siblings, scnode, NULL, 0, &sub) ||
                (!cam_tree_in_anyxml(siblings) && !lyd_find_sibling_opaq_next(siblings, scnode->name, &sub))) {
            /* may be an opaque node */
            ret = ly_set_add(&entries, sub, 1, NULL);
        }
        LY_CHECK_GOTO(ret, cleanup);
        order |= (entries.count > 1);

        for (j = 0; j < entries.count; ++j) {
            sub = entries.dnodes[j];

            /* when check */
            if ((sub->flags & CAM_HIDDEN) || ((search || (sub != set->when_node)) && cam_when_hides(set, sub))) {
                continue;
            } else if ((sub != set->when_node) && cam_when_pending(sub)) {
                if (!(options & LYXP_IGNORE_WHEN)) {
                    ret = LY_EINCOMPLETE;
                    goto cleanup;
                }
                cam_met_pending = 1;
            }

            /* pos filled later */
            set_insert_node(&result, sub, 0, LYXP_NODE_ELEM, result.used);
        }
    }

    /* move result to the set */
]=])
replace_range([=[
    /* create specific data instance if needed */
]=]
              [=[
    for (i = 0; i < set->used; ++i) {
        siblings = NULL;

]=] [=[
    /* the children of nested nodes are not in document order */
    order = cam_set_nested(set);

]=])
replace_once([=[
moveto_node_hash_child(struct lyxp_set *set, const struct lysc_node *scnode, const struct ly_path_predicate *predicates,
        uint32_t options)
{
    LY_ERR ret = LY_SUCCESS, r;
    uint32_t i;
    const struct lyd_node *siblings;
    struct lyxp_set result;
    struct lyd_node *sub, *inst = NULL;

    assert(scnode && (!(scnode->nodetype & (LYS_LIST | LYS_LEAFLIST)) || predicates));
]=] [=[
moveto_node_hash_child(struct lyxp_set *set, const struct lysc_node *scnode, const struct cam_search *search,
        uint32_t options)
{
    LY_ERR ret = LY_SUCCESS;
    uint32_t i, j;
    const struct lyd_node *siblings;
    struct lyxp_set result;
    struct lyd_node *sub;
    struct ly_set entries = {0};
    ly_bool order = 0;

    assert(scnode && (!(scnode->nodetype & (LYS_LIST | LYS_LEAFLIST)) || search));
]=])
replace_once([=[
    result.type = LYXP_SET_NUMBER;
    assert(!set_sort(set));

cleanup:
    lyxp_set_free_content(&result);
    lyd_free_tree(inst);
    return ret;
]=] [=[
    result.type = LYXP_SET_NUMBER;
    if (order) {
        cam_set_order(set);
    }
    assert(!set_sort(set));

cleanup:
    lyxp_set_free_content(&result);
    ly_set_erase(&entries, NULL);
    return ret;
]=])

replace_once([=[
            } else if (rc == LY_EINCOMPLETE) {
                return rc;
            } else if (rc == LY_EINVAL) {
                goto skip_children;
]=] [=[
            } else if (rc == LY_EINCOMPLETE) {
                lyxp_set_free_content(&ret_set);
                return rc;
            } else if (rc == LY_EINVAL) {
                goto skip_children;
]=])

# Sorting a set numbers its nodes with a walk that starts at the previous one.
# Starting over reused the walk's old state, which crashed when the last
# top-level node had no children, and never ended for a node inside anydata.
# Only the order of the numbers matters, so state nodes are counted as well.
replace_once("static LY_ERR moveto_op_comp(struct lyxp_set *set1, struct lyxp_set *set2, const char *op, ly_bool *result);"
             "static LY_ERR moveto_op_comp(struct lyxp_set *set1, struct lyxp_set *set2, const char *op, ly_bool *result);
static const struct lyd_node *moveto_axis_node_next_dfs_forward(const struct lyd_node *iter, const struct lyd_node *stop);
static LY_ERR moveto_node_check(const struct lyd_node *node, enum lyxp_node_type node_type, const struct lyxp_set *set,
        const char *node_name, uint32_t node_name_len, const struct lys_module *moveto_mod, enum lyxp_axis axis,
        uint32_t options);")
replace_range("    const struct lyd_node *elem = NULL, *top_sibling;"
              "    /* remember the last found node for next time */" [=[
    const struct lyd_node *elem = *prev ? *prev : root;
    uint32_t pos = *prev ? *prev_pos : 1;

    assert(!root->prev->next);

    if ((node_type == LYXP_NODE_ROOT) || (node_type == LYXP_NODE_ROOT_CONFIG)) {
        return 0;
    }

    while (elem && (elem != node)) {
        elem = moveto_axis_node_next_dfs_forward(elem, NULL);
        ++pos;
    }

    if (!elem) {
        if (!*prev) {
            /* we went from root and failed to find it, cannot be */
            LOGINT(LYD_CTX(node));
            return 0;
        }

        /* the node is before the previous one, start the search again from the beginning */
        *prev = NULL;
        return get_node_pos(node, node_type, root, root_type, prev, prev_pos);
    }

]=])

# The general sort compares every pair of nodes when a set is far from sorted,
# and numbers them from the start of the data. Constraints on every entry of a
# list repeat that. Start at the closest node that contains all of them, and walk
# only the children of nodes that contain some. The result of a single context
# node only needs its reverse axes turned around.
replace_once([=[
/**
 * @brief Get the first node on an axis for a context node.
]=] [=[
static const struct lyd_node *
cam_axis_elem(const struct lyd_node *node, enum lyxp_node_type node_type)
{
    return (node_type == LYXP_NODE_META) ? ((struct lyd_meta *)node)->parent : node;
}

/* Put a set in document order. */
static void
cam_set_order(struct lyxp_set *set)
{
    const struct lyd_node *elem, *first = NULL, *top = NULL;
    const struct lyd_meta *meta;
    struct lyxp_set_node *nodes;
    struct lyxp_set parents;
    uint32_t i, depth, deepest = 0, used = 0;
    ly_bool other = 0;

    if (set->used < 2) {
        return;
    }
    nodes = calloc(set->size, sizeof *nodes);
    if (!nodes) {
        set_sort(set);
        return;
    }

#define CAM_ORDER_NODE(NODE, TYPE) \
    if (set_dup_node_check(set, (struct lyd_node *)(NODE), TYPE, -1)) { \
        nodes[used].node = (struct lyd_node *)(NODE); \
        nodes[used++].type = TYPE; \
    }
#define CAM_ORDER_ELEM(ELEM) \
    CAM_ORDER_NODE(ELEM, LYXP_NODE_ELEM); \
    if (other) { \
        LY_LIST_FOR((ELEM)->meta, meta) { \
            CAM_ORDER_NODE(meta, LYXP_NODE_META); \
        } \
        CAM_ORDER_NODE(ELEM, LYXP_NODE_TEXT); \
    }

    CAM_ORDER_NODE(NULL, set->root_type);

    /* a node and its ancestors are in order without looking at their siblings */
    for (i = 0; i < set->used; ++i) {
        depth = 0;
        for (elem = cam_axis_elem(set->val.nodes[i].node, set->val.nodes[i].type); elem; elem = elem->parent) {
            ++depth;
        }
        if (depth > deepest) {
            deepest = depth;
            first = set->val.nodes[i].node;
            other = (set->val.nodes[i].type != LYXP_NODE_ELEM);
        }
    }
    if (!other && (set->used <= deepest + used)) {
        i = set->used;
        for (elem = first; elem; elem = elem->parent) {
            if (set_dup_node_check(set, elem, LYXP_NODE_ELEM, -1)) {
                nodes[--i].node = (struct lyd_node *)elem;
                nodes[i].type = LYXP_NODE_ELEM;
            }
        }
        if (i == used) {
            free(set->val.nodes);
            set->val.nodes = nodes;
            return;
        }
    }
    first = NULL;
    other = 0;

    /* the closest node that contains all of them */
    for (i = 0; i < set->used; ++i) {
        elem = cam_axis_elem(set->val.nodes[i].node, set->val.nodes[i].type);
        if (!elem) {
            continue;
        }
        other |= (set->val.nodes[i].type != LYXP_NODE_ELEM);
        if (!first) {
            first = top = elem;
        }
        while (top && !cam_contains(top, elem)) {
            top = top->parent;
        }
    }

    /* the nodes below it that contain some of them */
    set_init(&parents, set);
    for (i = 0; i < set->used; ++i) {
        elem = cam_axis_elem(set->val.nodes[i].node, set->val.nodes[i].type);
        for (elem = (elem && (elem != top)) ? elem->parent : NULL; elem && (elem != top); elem = elem->parent) {
            if (set_dup_node_check(&parents, elem, LYXP_NODE_ELEM, -1)) {
                break;
            }
            set_insert_node(&parents, elem, 0, LYXP_NODE_ELEM, parents.used);
        }
    }

    if (top) {
        CAM_ORDER_ELEM(top);
        elem = lyd_child_any(top);
    } else {
        for (elem = first; elem->parent; elem = elem->parent) {}
        for ( ; elem->prev->next; elem = elem->prev) {}
    }
    while (elem && (used < set->used)) {
        CAM_ORDER_ELEM(elem);
        if (set_dup_node_check(&parents, elem, LYXP_NODE_ELEM, -1)) {
            elem = lyd_child_any(elem);
            continue;
        }
        while (elem && !elem->next) {
            elem = (elem->parent == top) ? NULL : elem->parent;
        }
        elem = elem ? elem->next : NULL;
    }
#undef CAM_ORDER_ELEM
#undef CAM_ORDER_NODE
    lyxp_set_free_content(&parents);

    if (used < set->used) {
        free(nodes);
        set_sort(set);
        return;
    }
    free(set->val.nodes);
    set->val.nodes = nodes;
}

/**
 * @brief Get the first node on an axis for a context node.
]=])
replace_range([=[
/**
 * @brief Merge 2 sorted sets into one.]=]
              [=[
LY_ERR
lyxp_check_token(const struct ly_ctx *ctx, const struct lyxp_expr *exp, uint32_t tok_idx, enum lyxp_token want_tok)
]=] "")
replace_once([=[
    LY_ERR rc;

    if ((set1->type != LYXP_SET_NODE_SET) || (set2->type != LYXP_SET_NODE_SET)) {
        LOGVAL_DXPATH(set1, LY_VCODE_XP_INOP_2, "union", print_set_type(set1), print_set_type(set2));
]=] [=[
    uint32_t i;

    if ((set1->type != LYXP_SET_NODE_SET) || (set2->type != LYXP_SET_NODE_SET)) {
        LOGVAL_DXPATH(set1, LY_VCODE_XP_INOP_2, "union", print_set_type(set1), print_set_type(set2));
]=])
replace_once([=[
    rc = set_sorted_merge(set1, set2);
    LY_CHECK_RET(rc);
]=] [=[
    for (i = 0; i < set2->used; ++i) {
        const struct lyxp_set_node *item = &set2->val.nodes[i];

        if (!set_dup_node_check(set1, item->node, item->type, -1)) {
            set_insert_node(set1, item->node, 0, item->type, set1->used);
        }
    }
    lyxp_set_free_content(set2);
    cam_set_order(set1);
]=])
replace_once([=[
    /* move result to the set */
    lyxp_set_free_content(set);
    *set = result;
    result.type = LYXP_SET_NUMBER;

    /* sort the final set if the document order could have been broken */
    if (set->non_child_axis) {
        set_sort(set);
    } else {
        assert(!set_sort(set));
    }
]=] [=[
    /* move result to the set */
    ly_bool single = (set->used == 1);
    lyxp_set_free_content(set);
    *set = result;
    result.type = LYXP_SET_NUMBER;

    /* sort the final set if the document order could have been broken */
    if (set->non_child_axis && !single) {
        cam_set_order(set);
    } else if ((axis == LYXP_AXIS_ANCESTOR) || (axis == LYXP_AXIS_ANCESTOR_OR_SELF) ||
            (axis == LYXP_AXIS_PRECEDING) || (axis == LYXP_AXIS_PRECEDING_SIBLING)) {
        for (i = 0; i < set->used / 2; ++i) {
            struct lyxp_set_node item = set->val.nodes[i];

            set->val.nodes[i] = set->val.nodes[set->used - 1 - i];
            set->val.nodes[set->used - 1 - i] = item;
        }
    }
    assert(!set_sort(set));
]=])

# Summing stops at a node without a string value. Free the item first.
replace_once([=[
        rc = cast_node_set_to_string(&set_item, &str);
        LY_CHECK_RET(rc);
]=] [=[
        rc = cast_node_set_to_string(&set_item, &str);
        LY_CHECK_ERR_RET(rc, free(set_item.val.nodes), rc);
]=])

# The document root has no schema node.
replace_once([=[
                    sleaf = (struct lysc_node_leaf *)args[0]->val.scnodes[i].scnode;
]=] [=[
                    sleaf = (struct lysc_node_leaf *)args[0]->val.scnodes[i].scnode;
                    if (!sleaf) {
                        continue;
                    }
]=])

# The warning about a missing schema node names its parent, which is an item
# of the set. Adding nodes can move the set, so keep a copy of the item.
replace_once("            const struct lyxp_set_scnode *scparent = NULL;"
             "            const struct lyxp_set_scnode *scparent = NULL;
            struct lyxp_set_scnode parent_item;")
replace_once("                        scparent = &set->val.scnodes[i];"
             "                        parent_item = set->val.scnodes[i];
                        scparent = &parent_item;")

# A set stores metadata in place of a node, but it has no children, and the
# schema node that converts the other operand is that of its annotation.
replace_once([=[
            next = lyd_child_any(node);
]=] [=[
            next = (node_type == LYXP_NODE_META) ? NULL : lyd_child_any(node);
]=])
replace_once([=[
        for (i = 0; i < set->used; ++i) {
            if (moveto_mod && (set->val.nodes[i].type == LYXP_NODE_ELEM) &&
]=] [=[
        for (i = 0; i < set->used; ++i) {
            if (set->val.nodes[i].type == LYXP_NODE_META) {
                continue;
            }
            if (moveto_mod && (set->val.nodes[i].type == LYXP_NODE_ELEM) &&
]=])
replace_once([=[
    siblings = set->val.nodes[0].node ? lyd_child_any(set->val.nodes[0].node) : set->tree;
]=] [=[
    if (set->val.nodes[0].type == LYXP_NODE_META) {
        /* has no children, use the general search */
        rc = LY_ENOT;
        goto cleanup;
    }
    siblings = set->val.nodes[0].node ? lyd_child_any(set->val.nodes[0].node) : set->tree;
]=])
replace_once([=[
/**
 * @brief Set content canonization for comparisons.
]=] [=[
/* Whether the canonical form of a value is always its text. */
static ly_bool
cam_exact_text(const struct lysc_type *type)
{
    const char *id = LYSC_GET_TYPE_PLG(type->plugin_ref)->id;

    return !strcmp(id, "ly2 string") || !strcmp(id, "ly2 boolean") || !strcmp(id, "ly2 enumeration");
}

/* The canonical form of a text as a value of the type. */
static LY_ERR
cam_canonize(const struct ly_ctx *ctx, const struct lysc_type *type, const struct lysc_node *schema, const char *str,
        LY_VALUE_FORMAT format, void *prefix_data, char **canon)
{
    struct lyplg_type *type_plg = LYSC_GET_TYPE_PLG(type->plugin_ref);
    struct lyd_value value = {0};
    struct ly_err_item *err = NULL;
    const char *text;
    uint32_t *prev_lo, temp_lo = 0;
    LY_ERR rc;

    /* text that is not valid is no error */
    prev_lo = ly_temp_log_options(&temp_lo);
    rc = type_plg->store(ctx, type, str, strlen(str) * 8, 0, format, prefix_data, LYD_HINT_DATA, schema, &value, NULL,
            &err);
    ly_temp_log_options(prev_lo);
    ly_err_free(err);
    if (rc && (rc != LY_EINCOMPLETE)) {
        return rc;
    }

    text = LYSC_GET_TYPE_PLG(value.realtype->plugin_ref)->print(ctx, &value, LY_VALUE_CANON, NULL, NULL, NULL);
    *canon = text ? strdup(text) : NULL;
    type_plg->free(ctx, &value);
    LY_CHECK_ERR_RET(!*canon, LOGMEM(ctx), LY_EMEM);
    return LY_SUCCESS;
}

/**
 * @brief Set content canonization for comparisons.
]=])
replace_once([=[
    const struct lysc_type *type = NULL;
    const char *canon;
    LY_ERR r;
]=] [=[
    const struct lysc_type *type = NULL;
    const struct lyd_node *node = xp_node->node;
    char *canon;
    LY_ERR r;
]=])
# Some types of strings, such as IPv6 addresses, have a canonical form.
replace_once([=[
    if (!strncmp(type_plg->id, "ly2", 3) && ((type->basetype == LY_TYPE_STRING) || (type->basetype == LY_TYPE_BOOL) ||
            (type->basetype == LY_TYPE_ENUM))) {
]=] [=[
    if (cam_exact_text(type)) {
]=])
replace_once([=[
    struct lyplg_type *type_plg;

    /* is there anything to canonize even? */
]=] [=[

    /* is there anything to canonize even? */
]=])
replace_once([=[
    /* check for built-in types without required canonization */
    type_plg = LYSC_GET_TYPE_PLG(type->plugin_ref);
]=] [=[
    /* check for built-in types without required canonization */
]=])
# The text of a union value is only canonical for the member that has the value.
replace_once([=[
            type = ((struct lyd_node_term *)xp_node->node)->value.realtype;
        } else if (xp_node->type == LYXP_NODE_META) {
            type = ((struct lyd_meta *)xp_node->node)->value.realtype;
]=] [=[
            type = cam_union_value(&((struct lyd_node_term *)xp_node->node)->value)->realtype;
        } else if (xp_node->type == LYXP_NODE_META) {
            type = cam_union_value(&((struct lyd_meta *)xp_node->node)->value)->realtype;
            node = ((struct lyd_meta *)xp_node->node)->parent;
]=])
replace_once([=[
    r = lyd_value_validate3(xp_node->node->schema, set->val.str, strlen(set->val.str), set->format, set->prefix_data,
            LYD_HINT_DATA, NULL, 0, NULL, &canon);
    if (r && (r != LY_EINCOMPLETE)) {
]=] [=[
    r = cam_canonize(LYD_CTX(node), type, node->schema, set->val.str, set->format, set->prefix_data, &canon);
    LY_CHECK_RET(r == LY_EMEM, r);
    if (r) {
]=])
replace_once([=[
    set->val.str = strdup(canon);
    lydict_remove(set->ctx, canon);
    LY_CHECK_ERR_RET(!set->val.str, LOGMEM(set->ctx), LY_EMEM);

    return LY_SUCCESS;
]=] [=[
    set->val.str = canon;
    set->format = LY_VALUE_CANON;
    set->prefix_data = NULL;

    return LY_SUCCESS;
]=])
# An identity only has the name of its module if the text that it is compared with has
# such names, also after the conversion.
replace_once("set_comp_cast(&tmp1, set1, LYXP_SET_NUMBER, idx1)" "set_comp_cast(&tmp1, set1, LYXP_SET_NUMBER, idx1, prefixes)")
replace_once("set_comp_cast(&tmp1, set1, LYXP_SET_BOOLEAN, idx1)" "set_comp_cast(&tmp1, set1, LYXP_SET_BOOLEAN, idx1, prefixes)")
replace_once("set_comp_cast(&tmp1, set1, LYXP_SET_STRING, idx1)" "set_comp_cast(&tmp1, set1, LYXP_SET_STRING, idx1, prefixes)")
# Conversion changed the other operand for all the nodes that follow. Only text
# in the expression needs it, the text of another node is compared as it is.
replace_once([=[
    struct lyxp_set tmp1 = {0};
    LY_ERR rc = LY_SUCCESS;

    assert(set1->type == LYXP_SET_NODE_SET);
]=] [=[
    struct lyxp_set tmp1 = {0}, tmp2 = {0};
    ly_bool prefixes;
    LY_ERR rc = LY_SUCCESS;

    assert(set1->type == LYXP_SET_NODE_SET);

    /* canonize a copy of set2 */
    if ((set2->type == LYXP_SET_STRING) && (set2->format != LY_VALUE_CANON)) {
        set_fill_set(&tmp2, set2);
        LY_CHECK_ERR_GOTO(!tmp2.val.str, LOGMEM(set1->ctx); rc = LY_EMEM, cleanup);
        LY_CHECK_GOTO(rc = set_comp_canonize(&tmp2, &set1->val.nodes[idx1]), cleanup);
        set2 = &tmp2;
    }
    prefixes = (set2->type != LYXP_SET_STRING) || (set2->format != LY_VALUE_CANON) || set2->prefix_data;
]=])
replace_once([=[
    /* canonize set2 */
    LY_CHECK_GOTO(rc = set_comp_canonize(set2, &set1->val.nodes[idx1]), cleanup);
]=] [=[
    if (set2->type == LYXP_SET_NODE_SET) {
        tmp1.format = LY_VALUE_CANON;
        tmp1.prefix_data = (set1->format == LY_VALUE_SCHEMA_RESOLVED) ? set1->prefix_data : NULL;
    }
]=])
replace_once([=[
cleanup:
    lyxp_set_free_content(&tmp1);
    return rc;
]=] [=[
cleanup:
    lyxp_set_free_content(&tmp1);
    lyxp_set_free_content(&tmp2);
    return rc;
]=])
replace_once([=[
/**
 * @brief Execute the XPath string(object?) function. Returns LYXP_SET_STRING
]=] [=[
/* The string is the text of data, in which a name has the prefix that it has in the expression. */
static void
cam_set_text(struct lyxp_set *set)
{
    if (set->format != LY_VALUE_CANON) {
        set->prefix_data = (set->format == LY_VALUE_SCHEMA_RESOLVED) ? set->prefix_data : NULL;
        set->format = LY_VALUE_CANON;
    }
}

/**
 * @brief Execute the XPath string(object?) function. Returns LYXP_SET_STRING
]=])
replace_once([=[
    if (arg_count) {
        rc = lyxp_set_cast(args[0], LYXP_SET_STRING);
        LY_CHECK_RET(rc);
        set_fill_set(set, args[0]);
    } else {
        rc = lyxp_set_cast(set, LYXP_SET_STRING);
        LY_CHECK_RET(rc);
    }
]=] [=[
    struct lyxp_set *arg = arg_count ? args[0] : set;
    ly_bool string = (arg->type == LYXP_SET_STRING);

    rc = lyxp_set_cast(arg, LYXP_SET_STRING);
    LY_CHECK_RET(rc);
    if (!string) {
        cam_set_text(arg);
    }
    if (arg_count) {
        set_fill_set(set, arg);
    }
]=])

# Metadata replaced its element inside the set, which put the matches of a node
# in the wrong place and left the hash table of the set with other nodes in it.
# Collect the matches in a new set. Text nodes only change their type.
replace_once([=[
/**
 * @brief Move context @p set to an attribute. Result is LYXP_SET_NODE_SET.
]=] [=[
static LY_ERR
cam_set_meta(struct lyxp_set *set, const struct lys_module *mod, const char *ncname, uint32_t ncname_len, uint32_t options)
{
    struct lyxp_set result;
    struct lyd_meta *sub;
    uint32_t i;
    LY_ERR rc;

    set_init(&result, set);
    for (i = 0; i < set->used; ++i) {
        if (set->val.nodes[i].type != LYXP_NODE_ELEM) {
            continue;
        }
        LY_LIST_FOR(set->val.nodes[i].node->meta, sub) {
            /* the first instance of a sorted list has metadata that is never printed */
            if (!lyd_meta_is_internal(sub) && (!mod || (sub->annotation->module == mod)) &&
                    (!ncname || !ly_strncmp(sub->name, ncname, ncname_len))) {
                if (options & CAM_CHECK_PARENTS) {
                    rc = moveto_node_check(set->val.nodes[i].node, LYXP_NODE_ELEM, set, NULL, 0, NULL, LYXP_AXIS_SELF, options);
                    if (rc == LY_EINCOMPLETE) {
                        lyxp_set_free_content(&result);
                        return rc;
                    } else if (rc) {
                        break;
                    }
                }
                set_insert_node(&result, (struct lyd_node *)sub, set->val.nodes[i].pos, LYXP_NODE_META, result.used);
            }
        }
    }
    lyxp_set_free_content(set);
    *set = result;

    return LY_SUCCESS;
}

/**
 * @brief Move context @p set to an attribute. Result is LYXP_SET_NODE_SET.
]=])
replace_range([=[
    for (uint32_t i = 0; i < set->used; ) {
        ly_bool replaced = 0;

        /* only attributes of an elem (not dummy)]=]
              [=[
/**
 * @brief Move context @p set1 to union with @p set2.]=] [=[

    return cam_set_meta(set, mod, ncname, ncname_len, options);
}
]=])
replace_range([=[
    /* can be optimized similarly to moveto_node_alldesc() and save considerable amount of memory,
]=]
              [=[
/**
 * @brief Move context @p set1 single item to the result of a comparison.]=] [=[
    /* only the conditions of the nodes with the metadata matter */
    LY_CHECK_RET(xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options | LYXP_IGNORE_WHEN));

    return cam_set_meta(set, mod, ncname, ncname_len, options | CAM_CHECK_PARENTS);
}
]=])
replace_once([=[
{
    struct lyd_meta *sub;

    if (options & LYXP_SKIP_EXPR) {
]=] [=[
{
    if (options & LYXP_SKIP_EXPR) {
]=])
replace_range([=[
/**
 * @brief Remove a node from a set. Removing last node changes
]=]
              [=[
/**
 * @brief Remove a node from a set by setting its type to LYXP_NODE_NONE.
]=] "")
replace_once([=[
    struct lyd_meta *sub;
    struct lyxp_set *set_all_desc = NULL;
    LY_ERR rc;

]=] "")
replace_once([=[
                set->val.nodes[i].type = LYXP_NODE_TEXT;
]=] [=[
                set_remove_node_hash(set, set->val.nodes[i].node, LYXP_NODE_ELEM);
                set->val.nodes[i].type = LYXP_NODE_TEXT;
                set_insert_node_hash(set, set->val.nodes[i].node, LYXP_NODE_TEXT);
]=])
replace_once([=[
    if (set->val.nodes[idx].type == LYXP_NODE_ELEM) {
        set_remove_node_hash(set, set->val.nodes[idx].node, set->val.nodes[idx].type);
    }
]=] [=[
    set_remove_node_hash(set, set->val.nodes[idx].node, set->val.nodes[idx].type);
]=])

# A step looked for nodes in ways that differ from XPath 1.0. Text nodes were
# only found on the child axis and never by node(). Following and preceding
# nodes had to start at a sibling, and ancestors counted as preceding. Children
# of nested nodes were returned parent by parent, and "*" selected the root.
# These options tell the search which test it runs.
replace_once("static const struct lyd_node *moveto_axis_node_next_dfs_forward(const struct lyd_node *iter, const struct lyd_node *stop);"
             "static const struct lyd_node *moveto_axis_node_next_dfs_forward(const struct lyd_node *iter, const struct lyd_node *stop);
static LY_ERR moveto_attr(struct lyxp_set *set, const struct lys_module *mod, const char *ncname, uint32_t ncname_len,
        uint32_t options);

#define CAM_NODE_TEST     0x10000   /* node() */
#define CAM_TEXT_TEST     0x20000   /* text() */
#define CAM_CHECK_PARENTS 0x40000   /* conditions of the context nodes were not checked */
#define CAM_LIMIT(OPTIONS) ((OPTIONS) >> 19)    /* how many nodes on the axis are needed, 0 for all */")
replace_once([=[
    if ((node_type == LYXP_NODE_ROOT_CONFIG) || (node_type == LYXP_NODE_ROOT)) {
        assert(node_type == set->root_type);

        if (node_name || moveto_mod) {
            /* root will not match a specific node */
            return LY_ENOT;
        }
        return LY_SUCCESS;
    } else if (node_type != LYXP_NODE_ELEM) {
        /* other types will not match */
        return LY_ENOT;
    }
]=] [=[
    if ((node_type != LYXP_NODE_ELEM) && (node_type != LYXP_NODE_TEXT)) {
        assert((node_type == set->root_type) || (node_type == LYXP_NODE_META));

        return (options & CAM_NODE_TEST) ? LY_SUCCESS : LY_ENOT;
    } else if ((node_type == LYXP_NODE_ELEM) ? (options & CAM_TEXT_TEST) : !(options & (CAM_NODE_TEST | CAM_TEXT_TEST))) {
        return LY_ENOT;
    }
]=])
replace_once([=[
    if (node != set->when_node) {
        ly_bool pending = cam_when_pending(node);
]=] [=[
    if ((node_type == LYXP_NODE_TEXT) && cam_when_hides(set, node)) {
        /* a dummy context node has no value */
        return LY_ENOT;
    }
    if (node != set->when_node) {
        ly_bool pending = cam_when_pending(node);
]=])
replace_once("                (axis == LYXP_AXIS_FOLLOWING) || (axis == LYXP_AXIS_PRECEDING)) {
            for ("
             "                (axis == LYXP_AXIS_FOLLOWING) || (axis == LYXP_AXIS_PRECEDING) || (options & CAM_CHECK_PARENTS)) {
            for (")
replace_once([=[
    /* just like moving to a node with no restrictions */
    return moveto_node(set, NULL, NULL, 0, axis, options);
]=] [=[
    if (axis == LYXP_AXIS_ATTRIBUTE) {
        return moveto_attr(set, NULL, NULL, 0, options);
    }

    /* just like moving to a node with no restrictions */
    return moveto_node(set, NULL, NULL, 0, axis, options | CAM_NODE_TEST);
]=])
# The schema has no metadata to look for.
replace_once([=[
    if (options & LYXP_SCNODE_ALL) {
        return moveto_scnode(set, NULL, NULL, 0, axis, options);
    }
]=] [=[
    if (options & LYXP_SCNODE_ALL) {
        if (axis == LYXP_AXIS_ATTRIBUTE) {
            set_scnode_clear_ctx(set, LYXP_SET_SCNODE_ATOM_NODE);
            return LY_SUCCESS;
        }
        return moveto_scnode(set, NULL, NULL, 0, axis, options);
    }
]=])
replace_once([=[
    uint32_t i;

    if (options & LYXP_SCNODE_ALL) {
        set_scnode_clear_ctx(set, LYXP_SET_SCNODE_ATOM_VAL);
        return LY_SUCCESS;
    }

    if (set->type != LYXP_SET_NODE_SET) {
        LOGVAL_DXPATH(set, LY_VCODE_XP_INCTX, print_set_type(set), "text()");
]=] [=[
    if (options & LYXP_SCNODE_ALL) {
        set_scnode_clear_ctx(set, LYXP_SET_SCNODE_ATOM_VAL);
        return LY_SUCCESS;
    }

    if (set->type != LYXP_SET_NODE_SET) {
        LOGVAL_DXPATH(set, LY_VCODE_XP_INCTX, print_set_type(set), "text()");
]=])
replace_range([=[
    if (axis != LYXP_AXIS_CHILD) {
        /* even following and preceding axescan return text nodes, but whatever */
]=]
              [=[
/**
 * @brief Skip prefix and return corresponding module.]=] [=[
    if (axis == LYXP_AXIS_ATTRIBUTE) {
        lyxp_set_free_content(set);
        return LY_SUCCESS;
    }

    return moveto_node(set, NULL, NULL, 0, axis, options | CAM_TEXT_TEST);
}
]=])

# Text and metadata take the position of their element. The children of the
# element follow metadata.
replace_once([=[
/**
 * @brief Get the first node on an axis for a context node.
]=] [=[
static const struct lyd_node *
cam_preceding(const struct lyd_node *iter, const struct lyd_node *elem)
{
    do {
        iter = moveto_axis_node_next_dfs_backward(iter, NULL);
    } while (iter && cam_contains(iter, elem));
    return iter;
}

/* Whether a later item of a sorted set is inside another one. */
static ly_bool
cam_item_contains(const struct lyxp_set_node *outer, const struct lyxp_set_node *item)
{
    if ((outer->type == LYXP_NODE_ROOT) || (outer->type == LYXP_NODE_ROOT_CONFIG)) {
        return 1;
    }
    return (outer->type == LYXP_NODE_ELEM) && cam_contains(outer->node, cam_axis_elem(item->node, item->type));
}

/* Whether an element of a sorted set is inside another one. The first element
 * that is directly follows the outer one, not counting text and metadata. */
static ly_bool
cam_set_nested(const struct lyxp_set *set)
{
    const struct lyxp_set_node *outer = NULL;
    uint32_t i;

    for (i = 0; i < set->used; ++i) {
        if ((set->val.nodes[i].type == LYXP_NODE_META) || (set->val.nodes[i].type == LYXP_NODE_TEXT)) {
            continue;
        } else if (outer && cam_item_contains(outer, &set->val.nodes[i])) {
            return 1;
        }
        outer = &set->val.nodes[i];
    }
    return 0;
}

/**
 * @brief Get the first node on an axis for a context node.
]=])
replace_once([=[
    case LYXP_AXIS_FOLLOWING:
    case LYXP_AXIS_FOLLOWING_SIBLING:
        if (node_type == LYXP_NODE_ELEM) {
            /* first next sibling */
            next = node->next;
]=] [=[
    case LYXP_AXIS_FOLLOWING:
        next = cam_axis_elem(node, node_type);
        if (node_type == LYXP_NODE_META) {
            next = moveto_axis_node_next_dfs_forward(next, NULL);
        } else {
            while (next && !next->next) {
                next = next->parent;
            }
            next = next ? next->next : NULL;
        }
        next_type = next ? LYXP_NODE_ELEM : 0;
        break;

    case LYXP_AXIS_FOLLOWING_SIBLING:
        if (node_type == LYXP_NODE_ELEM) {
            /* first next sibling */
            next = node->next;
]=])
replace_once([=[
        if ((node_type == LYXP_NODE_ELEM) && node->prev->next) {
            /* skip ancestors */
            next = moveto_axis_node_next_dfs_backward(node, NULL);
            assert(next);
            next_type = LYXP_NODE_ELEM;
        } /* else no sibling */
]=] [=[
        node = cam_axis_elem(node, node_type);
        next = node ? cam_preceding(node, node) : NULL;
        next_type = next ? LYXP_NODE_ELEM : 0;
]=])
replace_once("        next = moveto_axis_node_next_dfs_backward(*iter, NULL);"
             "        next = cam_preceding(*iter, cam_axis_elem(node, node_type));")

# Evaluate a step for all the context nodes at once, visiting each part of the
# data once even if it is on the axis of many of them.
replace_once([=[
/**
 * @brief Move context @p set to a node. Result is LYXP_SET_NODE_SET. Context position aware.
]=] [=[
/* The function that inserts a node only logs a failure. */
static LY_ERR
cam_append_node(struct lyxp_set *set, const struct lyd_node *node, uint32_t pos, enum lyxp_node_type type)
{
    uint32_t used = set->used;

    set_insert_node(set, node, pos, type, used);
    return (set->used > used) ? LY_SUCCESS : LY_EMEM;
}

struct cam_step {
    struct lyxp_set *set;           /* context nodes in document order */
    struct lyxp_set result;
    const struct lys_module *mod;
    const char *name;
    uint32_t name_len;
    enum lyxp_axis axis;
    uint32_t options;
};

static LY_ERR
cam_step_add(struct cam_step *step, const struct lyd_node *node, enum lyxp_node_type type)
{
    LY_ERR rc = moveto_node_check(node, type, step->set, step->name, step->name_len, step->mod, step->axis, step->options);

    if (rc) {
        return (rc == LY_EINCOMPLETE) ? rc : LY_SUCCESS;
    }
    /* children are only reached from their parent */
    if ((step->axis == LYXP_AXIS_CHILD) || !set_dup_node_check(&step->result, node, type, -1)) {
        return cam_append_node(&step->result, node, 0, type);
    }
    return LY_SUCCESS;
}

/* The text of an element is a node that exists only in a set. */
static LY_ERR
cam_step_add_text(struct cam_step *step, const struct lyd_node *node)
{
    const char *value;

    if (!(step->options & (CAM_NODE_TEST | CAM_TEXT_TEST)) ||
            (node->schema ? !(node->schema->nodetype & LYD_NODE_TERM) : (lyd_child(node) != NULL))) {
        return LY_SUCCESS;
    }
    value = lyd_get_value(node);
    LY_CHECK_RET(!value, LY_EMEM);
    return value[0] ? cam_step_add(step, node, LYXP_NODE_TEXT) : LY_SUCCESS;
}

/* Add the children of a context node. The children of a context node further
 * down belong between the child it is in and the next one. */
static LY_ERR
cam_step_add_children(struct cam_step *step, uint32_t *idx)
{
    struct lyxp_set *set = step->set;
    const struct lyxp_set_node *item = &set->val.nodes[*idx];
    const struct lyd_node *iter = NULL;
    enum lyxp_node_type iter_type = 0;

    /* metadata directly follows its element and has no children */
    do {
        ++(*idx);
    } while ((*idx < set->used) && (set->val.nodes[*idx].type == LYXP_NODE_META));

    if (item->type == LYXP_NODE_ELEM) {
        LY_CHECK_RET(cam_step_add_text(step, item->node));
    }
    while (!moveto_axis_node_next(&iter, &iter_type, item->node, item->type, LYXP_AXIS_CHILD, set)) {
        LY_CHECK_RET(cam_step_add(step, iter, iter_type));
        if (CAM_LIMIT(step->options) && (step->result.used >= CAM_LIMIT(step->options))) {
            break;
        }
        while ((*idx < set->used) &&
                cam_contains(iter, cam_axis_elem(set->val.nodes[*idx].node, set->val.nodes[*idx].type))) {
            LY_CHECK_RET(cam_step_add_children(step, idx));
        }
    }
    return LY_SUCCESS;
}

/* Add the nodes on any other axis of a context node. */
static LY_ERR
cam_step_add_axis(struct cam_step *step, const struct lyxp_set_node *item)
{
    enum lyxp_axis axis = step->axis;
    const struct lyd_node *iter = NULL;
    enum lyxp_node_type iter_type = 0;
    ly_bool texts, chain;

    texts = (axis == LYXP_AXIS_DESCENDANT) || (axis == LYXP_AXIS_DESCENDANT_OR_SELF) || (axis == LYXP_AXIS_FOLLOWING) ||
            (axis == LYXP_AXIS_PRECEDING);
    chain = (step->set->used > 1) && ((axis == LYXP_AXIS_ANCESTOR) || (axis == LYXP_AXIS_ANCESTOR_OR_SELF) ||
            (axis == LYXP_AXIS_FOLLOWING_SIBLING) || (axis == LYXP_AXIS_PRECEDING_SIBLING));

    if (((axis == LYXP_AXIS_DESCENDANT) && (item->type == LYXP_NODE_ELEM)) ||
            ((axis == LYXP_AXIS_FOLLOWING) && (item->type == LYXP_NODE_META))) {
        LY_CHECK_RET(cam_step_add_text(step, cam_axis_elem(item->node, item->type)));
        if (CAM_LIMIT(step->options) && (step->result.used >= CAM_LIMIT(step->options))) {
            return LY_SUCCESS;
        }
    }
    while (!moveto_axis_node_next(&iter, &iter_type, item->node, item->type, axis, step->set)) {
        if (texts && (axis == LYXP_AXIS_PRECEDING)) {
            LY_CHECK_RET(cam_step_add_text(step, iter));
        }
        LY_CHECK_RET(cam_step_add(step, iter, iter_type));
        if (texts && (axis != LYXP_AXIS_PRECEDING) && (iter_type == LYXP_NODE_ELEM)) {
            LY_CHECK_RET(cam_step_add_text(step, iter));
        }
        if (CAM_LIMIT(step->options) && (step->result.used >= CAM_LIMIT(step->options))) {
            /* a reverse axis starts with the nearest node, too */
            break;
        }
        if (chain && (iter_type == LYXP_NODE_ELEM) && ((iter != item->node) || (iter_type != item->type)) &&
                set_dup_node_check(step->set, iter, iter_type, -1)) {
            /* the rest is on the axis of this context node, too */
            break;
        }
    }
    return LY_SUCCESS;
}

/**
 * @brief Move context @p set to a node. Result is LYXP_SET_NODE_SET. Context position aware.
]=])
replace_range([=[
    LY_ERR r, rc = LY_SUCCESS;
    const struct lyd_node *iter;
    enum lyxp_node_type iter_type;
    struct lyxp_set result;
    uint32_t i;

    if (options & LYXP_SKIP_EXPR) {
]=]
              [=[
/* The type that a leaf has the values of. */]=] [=[
    LY_ERR rc = LY_SUCCESS;
    struct cam_step step = {.set = set, .mod = moveto_mod, .name = ncname, .name_len = ncname_len, .axis = axis,
        .options = options};
    const struct lyxp_set_node *outer = NULL, *item;
    uint32_t i, last = set->used;
    ly_bool order = 0;

    if (options & LYXP_SKIP_EXPR) {
        return LY_SUCCESS;
    }

    if (set->type != LYXP_SET_NODE_SET) {
        LOGVAL_DXPATH(set, LY_VCODE_XP_INOP_1, "path operator", print_set_type(set));
        return LY_EVALID;
    }

    set_init(&step.result, set);

    i = 0;
    switch (axis) {
    case LYXP_AXIS_FOLLOWING:
        /* whatever follows any context node follows the one that ends first */
        while ((i + 1 < last) && cam_item_contains(&set->val.nodes[i], &set->val.nodes[i + 1])) {
            ++i;
        }
        last = last ? i + 1 : 0;
        break;
    case LYXP_AXIS_PRECEDING:
        /* whatever precedes any context node precedes the last one */
        i = last ? last - 1 : 0;
        break;
    case LYXP_AXIS_CHILD:
    case LYXP_AXIS_DESCENDANT:
    case LYXP_AXIS_DESCENDANT_OR_SELF:
    case LYXP_AXIS_SELF:
        break;
    default:
        order = last > 1;
        break;
    }

    while (!rc && (i < last)) {
        if (axis == LYXP_AXIS_CHILD) {
            rc = cam_step_add_children(&step, &i);
            continue;
        }

        item = &set->val.nodes[i++];
        if ((axis == LYXP_AXIS_DESCENDANT) || (axis == LYXP_AXIS_DESCENDANT_OR_SELF)) {
            if (outer && cam_item_contains(outer, item)) {
                if (item->type != LYXP_NODE_META) {
                    continue;
                }
                /* not a descendant, but its position is between them */
                order = 1;
            } else if (item->type != LYXP_NODE_META) {
                outer = item;
            }
        }
        rc = cam_step_add_axis(&step, item);
    }
    if (rc) {
        lyxp_set_free_content(&step.result);
        return rc;
    }

    /* move result to the set */
    lyxp_set_free_content(set);
    *set = step.result;
    if (order) {
        cam_set_order(set);
    } else if ((axis == LYXP_AXIS_ANCESTOR) || (axis == LYXP_AXIS_ANCESTOR_OR_SELF) ||
            (axis == LYXP_AXIS_PRECEDING) || (axis == LYXP_AXIS_PRECEDING_SIBLING)) {
        for (i = 0; i < set->used / 2; ++i) {
            struct lyxp_set_node node = set->val.nodes[i];

            set->val.nodes[i] = set->val.nodes[set->used - 1 - i];
            set->val.nodes[set->used - 1 - i] = node;
        }
    }
    assert(!set_sort(set));

    return LY_SUCCESS;
}
]=])

# The schema does not tell which children an anydata or opaque node has.
replace_once([=[
    } else if (node->schema && (!*found || (lysc_data_parent(*found) != node->schema))) {
]=] [=[
    } else if ((!node->schema || (node->schema->nodetype & LYD_NODE_ANY)) && lyd_child_any(node)) {
        return LY_ENOT;
    } else if (node->schema && (!*found || (lysc_data_parent(*found) != node->schema))) {
]=])
# At schema level, "self::name" kept nodes with any name. A module was rejected
# if one of them had the condition with the step.
replace_once([=[
    case LYXP_AXIS_SELF:
        if ((*in_ctx == LYXP_SET_SCNODE_START) || (*in_ctx == LYXP_SET_SCNODE_ATOM_CTX)) {
            /* additionally put the start node into context */
            *in_ctx = LYXP_SET_SCNODE_ATOM_CTX;
            return LY_SUCCESS;
        }
        break;
    case LYXP_AXIS_PARENT:
]=] [=[
    case LYXP_AXIS_SELF:
        /* a node that passes the test is put into context again */
    case LYXP_AXIS_PARENT:
]=])
# The search below a node went on with the top-level nodes of its module.
replace_once([=[
            next_type = LYXP_NODE_ELEM;
            break;
        } /* else get next top-level node just like a child */
]=] [=[
            next_type = LYXP_NODE_ELEM;
            break;
        } else if (scnode && ((axis == LYXP_AXIS_DESCENDANT) || (axis == LYXP_AXIS_DESCENDANT_OR_SELF))) {
            break;
        } /* else get next top-level node just like a child */
]=])
# "//" added a nested node both below its parent and on its own.
replace_once("    rc = xpath_pi_node(set, LYXP_AXIS_CHILD, options | LYXP_IGNORE_WHEN);"
             "    rc = moveto_node(set, NULL, NULL, 0, LYXP_AXIS_CHILD, options | LYXP_IGNORE_WHEN);")
replace_once([=[
        /* TREE DFS */
        start = set->val.nodes[i].node;
]=] [=[
        /* TREE DFS */
        if (start && cam_contains(start, set->val.nodes[i].node)) {
            continue;
        }
        start = set->val.nodes[i].node;
]=])
replace_once([=[
    uint32_t i;
    const struct lyd_node *next, *elem, *start;
    struct lyxp_set ret_set;
    LY_ERR rc;

    if (options & LYXP_SKIP_EXPR) {
        return LY_SUCCESS;
    }

    if (set->type != LYXP_SET_NODE_SET) {
        LOGVAL_DXPATH(set, LY_VCODE_XP_INOP_1, "path operator", print_set_type(set));
        return LY_EVALID;
    }

    /* replace the original nodes (and throws away all text and meta nodes, root is replaced by a child) */
]=] [=[
    uint32_t i;
    const struct lyd_node *next, *elem, *start = NULL;
    struct lyxp_set ret_set;
    LY_ERR rc;

    if (options & LYXP_SKIP_EXPR) {
        return LY_SUCCESS;
    }

    if (set->type != LYXP_SET_NODE_SET) {
        LOGVAL_DXPATH(set, LY_VCODE_XP_INOP_1, "path operator", print_set_type(set));
        return LY_EVALID;
    }

    /* replace the original nodes (and throws away all text and meta nodes, root is replaced by a child) */
]=])
replace_once([=[
                if (set_dup_node_check(set, elem, LYXP_NODE_ELEM, i)) {
                    /* the node is a duplicate, we'll process it later in the set */
                    goto skip_children;
                }
]=] "")
# At schema level, "//self::name" must not refer to nodes with another name.
replace_once([=[
                if (all_desc) {
                    /* "//" == "/descendant-or-self::node()/" */
                    rc = xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options);
                    LY_CHECK_GOTO(rc, cleanup);
                }
                rc = moveto_scnode(]=] [=[
                if (all_desc && cam_desc_axis(axis)) {
                    axis = cam_desc_axis(axis);
                } else if (all_desc) {
                    /* "//" == "/descendant-or-self::node()/" */
                    rc = xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options);
                    LY_CHECK_GOTO(rc, cleanup);
                }
                rc = moveto_scnode(]=])
# "//" in front of node() and text() was read as "/". It selected all the nodes
# below the context first, which waits for the conditions of nodes that the step
# does not select.
replace_once([=[
/**
 * @brief Evaluate NameTest and any following Predicates. Logs directly on error.
]=] [=[
/* The axis that leads to the same nodes as "//" in front of a step on @p axis. */
static enum lyxp_axis
cam_desc_axis(enum lyxp_axis axis)
{
    switch (axis) {
    case LYXP_AXIS_CHILD:
    case LYXP_AXIS_DESCENDANT:
        return LYXP_AXIS_DESCENDANT;
    case LYXP_AXIS_SELF:
    case LYXP_AXIS_DESCENDANT_OR_SELF:
        return LYXP_AXIS_DESCENDANT_OR_SELF;
    default:
        return 0;
    }
}

static ly_bool
cam_text_test(const struct lyxp_expr *exp, uint32_t idx)
{
    return (exp->tokens[idx] == LYXP_TOKEN_NODETYPE) && (exp->expr[exp->tok_pos[idx]] == 't');
}

/* Whether a step is "text()" on an axis without text nodes. A text node has no
 * siblings, as no element has both a value and children. */
static ly_bool
cam_no_text(const struct lyxp_expr *exp, uint32_t idx, enum lyxp_axis axis)
{
    if (!cam_text_test(exp, idx)) {
        return 0;
    }
    return (axis == LYXP_AXIS_ATTRIBUTE) || (axis == LYXP_AXIS_PARENT) || (axis == LYXP_AXIS_ANCESTOR) ||
           (axis == LYXP_AXIS_FOLLOWING_SIBLING) || (axis == LYXP_AXIS_PRECEDING_SIBLING);
}

/**
 * @brief Evaluate NameTest and any following Predicates. Logs directly on error.
]=])
replace_once([=[
                if (all_desc) {
                    /* "//" == "/descendant-or-self::node()/" */
                    rc = xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options);
                    LY_CHECK_GOTO(rc, cleanup);
                }
                rc = moveto_node(set, moveto_mod, ncname, ncname_len, axis, options);
]=] [=[
                if (all_desc && cam_desc_axis(axis)) {
                    axis = cam_desc_axis(axis);
                } else if (all_desc) {
                    /* "//" == "/descendant-or-self::node()/" */
                    rc = xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options);
                    LY_CHECK_GOTO(rc, cleanup);
                }
                rc = moveto_node(set, moveto_mod, ncname, ncname_len, axis, options);
]=])
replace_once([=[
    LY_ERR rc;

    (void)all_desc;

    if (!(options & LYXP_SKIP_EXPR)) {
]=] [=[
    LY_ERR rc;

    if (!(options & LYXP_SKIP_EXPR)) {
        if (all_desc && (set->type == LYXP_SET_NODE_SET)) {
            if (cam_desc_axis(axis)) {
                axis = cam_desc_axis(axis);
            } else if (cam_no_text(exp, *tok_idx, axis)) {
                struct lyxp_set result;

                set_init(&result, set);
                lyxp_set_free_content(set);
                *set = result;
            } else if (axis == LYXP_AXIS_ATTRIBUTE) {
                LY_CHECK_RET(xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options | LYXP_IGNORE_WHEN));
                options |= CAM_CHECK_PARENTS;
            } else {
                rc = xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options);
                LY_CHECK_RET(rc);
            }
        }
]=])

# A predicate filters the nodes found from one context node. Positions counted
# through the nodes of all of them. Evaluate the step for each context node if
# its predicates can use a position, which most of them do not.
replace_once([=[
/**
 * @brief Evaluate RelativeLocationPath. Logs directly on error.
]=] [=[
static ly_bool
cam_number_function(const char *name, uint32_t len)
{
    static const char *names[] = {"count", "sum", "number", "floor", "ceiling", "round", "string-length", "enum-value"};

    for (uint32_t i = 0; i < sizeof names / sizeof *names; ++i) {
        if (!ly_strncmp(names[i], name, len)) {
            return 1;
        }
    }
    return 0;
}

/* Whether the value of the expression in tokens @p i to @p end is a number, or
 * depends on the position of the context node. */
static ly_bool
cam_positional_expr(const struct lyxp_expr *exp, uint32_t i, uint32_t end)
{
    uint32_t start = i, depth = 0, brackets = 0, closed = 0;
    ly_bool number = 0, boolean = 0;

    for ( ; i < end; ++i) {
        const char *str = exp->expr + exp->tok_pos[i];

        if (exp->tokens[i] == LYXP_TOKEN_BRACK1) {
            ++brackets;
        } else if (exp->tokens[i] == LYXP_TOKEN_BRACK2) {
            --brackets;
        }
        if (brackets) {
            /* a predicate has a position of its own */
            continue;
        }

        switch (exp->tokens[i]) {
        case LYXP_TOKEN_PAR1:
            ++depth;
            break;
        case LYXP_TOKEN_PAR2:
            if (!--depth && !closed) {
                closed = i;
            }
            break;
        case LYXP_TOKEN_FUNCNAME:
            if (!ly_strncmp("position", str, exp->tok_len[i]) || !ly_strncmp("last", str, exp->tok_len[i])) {
                return 1;
            }
            break;
        case LYXP_TOKEN_OPER_MATH:
            number |= !depth;
            break;
        case LYXP_TOKEN_OPER_LOG:
        case LYXP_TOKEN_OPER_EQUAL:
        case LYXP_TOKEN_OPER_NEQUAL:
        case LYXP_TOKEN_OPER_COMP:
            boolean |= !depth;
            break;
        default:
            break;
        }
    }
    if (boolean || number) {
        return !boolean;
    }

    switch (exp->tokens[start]) {
    case LYXP_TOKEN_NUMBER:
    case LYXP_TOKEN_VARREF:
        return 1;
    case LYXP_TOKEN_FUNCNAME:
        return cam_number_function(exp->expr + exp->tok_pos[start], exp->tok_len[start]);
    case LYXP_TOKEN_PAR1:
        /* anything after the parentheses makes it a path */
        return (closed == end - 1) && cam_positional_expr(exp, start + 1, closed);
    default:
        return 0;
    }
}

/* Whether any of the predicates at @p idx can depend on the position of a node. */
static ly_bool
cam_positional(const struct lyxp_expr *exp, uint32_t idx)
{
    uint32_t start, depth;

    while ((idx < exp->used) && (exp->tokens[idx] == LYXP_TOKEN_BRACK1)) {
        start = ++idx;
        for (depth = 1; depth; ++idx) {
            if (exp->tokens[idx] == LYXP_TOKEN_BRACK1) {
                ++depth;
            } else if (exp->tokens[idx] == LYXP_TOKEN_BRACK2) {
                --depth;
            }
        }
        if (cam_positional_expr(exp, start, idx - 1)) {
            return 1;
        }
    }
    return 0;
}

static LY_ERR
cam_eval_step(const struct lyxp_expr *exp, uint32_t *tok_idx, enum lyxp_axis axis, ly_bool all_desc, struct lyxp_set *set,
        uint32_t options)
{
    LY_ERR (*eval)(const struct lyxp_expr *, uint32_t *, enum lyxp_axis, ly_bool, struct lyxp_set *, uint32_t);
    LY_ERR rc = LY_SUCCESS;
    struct lyxp_set result, single;
    uint32_t i, j, start = *tok_idx, predicate, limit = 0;
    ly_bool order;

    if (exp->tokens[start] == LYXP_TOKEN_NAMETEST) {
        eval = eval_name_test_with_predicate;
        predicate = start + 1;
    } else {
        /* the test has parentheses */
        eval = eval_node_type_with_predicate;
        predicate = start + 3;
        if (cam_text_test(exp, start) && (axis == LYXP_AXIS_ANCESTOR_OR_SELF)) {
            /* only the context node can be a text node */
            axis = LYXP_AXIS_SELF;
        }
    }

    if ((options & (LYXP_SKIP_EXPR | LYXP_SCNODE_ALL)) || (set->type != LYXP_SET_NODE_SET) ||
            !cam_positional(exp, predicate) || cam_no_text(exp, start, axis)) {
        return eval(exp, tok_idx, axis, all_desc, set, options);
    }

    /* [N] needs only the first nodes on the axis */
    if ((exp->tokens[predicate + 1] == LYXP_TOKEN_NUMBER) && (exp->tokens[predicate + 2] == LYXP_TOKEN_BRACK2)) {
        for (i = 0; (i < exp->tok_len[predicate + 1]) && (limit < 400); ++i) {
            char c = exp->expr[exp->tok_pos[predicate + 1] + i];

            if (!isdigit(c)) {
                break;
            }
            limit = limit * 10 + (c - '0');
        }
        if (i < exp->tok_len[predicate + 1]) {
            limit = 0;
        }
    }

    if ((set->used < 2) && !all_desc) {
        return eval(exp, tok_idx, axis, 0, set, options | (limit << 19));
    }

    if (all_desc) {
        if (cam_desc_axis(axis) || (axis == LYXP_AXIS_ATTRIBUTE)) {
            /* as for other predicates, only the conditions of the selected nodes matter */
            LY_CHECK_RET(xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options | LYXP_IGNORE_WHEN));
            options |= CAM_CHECK_PARENTS;
        } else {
            LY_CHECK_RET(xpath_pi_node(set, LYXP_AXIS_DESCENDANT_OR_SELF, options));
        }
        if (!set->used) {
            return eval(exp, tok_idx, axis, 0, set, options);
        }
    }

    order = ((axis != LYXP_AXIS_CHILD) && (axis != LYXP_AXIS_SELF) && (axis != LYXP_AXIS_ATTRIBUTE)) || cam_set_nested(set);
    options |= limit << 19;
    set_init(&result, set);
    for (i = 0; !rc && (i < set->used); ++i) {
        set_init(&single, set);
        *tok_idx = start;
        rc = cam_append_node(&single, set->val.nodes[i].node, set->val.nodes[i].pos, set->val.nodes[i].type);
        if (!rc) {
            rc = eval(exp, tok_idx, axis, 0, &single, options);
        }
        for (j = 0; !rc && (j < single.used); ++j) {
            struct lyxp_set_node *item = &single.val.nodes[j];

            if (!order || !set_dup_node_check(&result, item->node, item->type, -1)) {
                rc = cam_append_node(&result, item->node, item->pos, item->type);
            }
        }
        result.not_found |= single.not_found;
        lyxp_set_free_content(&single);
    }
    if (rc) {
        lyxp_set_free_content(&result);
        return rc;
    }
    lyxp_set_free_content(set);
    *set = result;
    if (order) {
        cam_set_order(set);
    }
    assert(!set_sort(set));

    return LY_SUCCESS;
}

/**
 * @brief Evaluate RelativeLocationPath. Logs directly on error.
]=])
replace_once("            rc = eval_name_test_with_predicate(exp, tok_idx, axis, all_desc, set, options);"
             "            rc = cam_eval_step(exp, tok_idx, axis, all_desc, set, options);")
replace_once("            rc = eval_node_type_with_predicate(exp, tok_idx, axis, all_desc, set, options);"
             "            rc = cam_eval_step(exp, tok_idx, axis, all_desc, set, options);")
# The options are for the step, not for the paths inside its predicates. Paths
# there search top-level nodes one by one, so evaluate a value that is the same
# for every node only once.
replace_once([=[
/**
 * @brief Evaluate Predicate. Logs directly on error.
]=] [=[
struct cam_operand {
    const struct lyxp_expr *exp;
    uint32_t start;         /**< first token of the operand, 0 if there is none */
    uint32_t end;           /**< token after the operand, 0 until it was evaluated */
    struct lyxp_set value;
};

static ly_bool cam_uses_context(const struct lyxp_expr *exp, uint32_t i, uint32_t end, ly_bool one_parent);

static ly_bool
cam_one_parent(const struct lyxp_set *set)
{
    uint32_t i;

    for (i = 0; i < set->used; ++i) {
        if ((set->val.nodes[i].type != LYXP_NODE_ELEM) || (set->val.nodes[i].node->parent != set->val.nodes[0].node->parent)) {
            return 0;
        }
    }
    return 1;
}

/* Find the right operand of the first equality in a predicate, if its value is
 * the same for all the nodes in @p set. */
static uint32_t
cam_fixed_operand(const struct lyxp_expr *exp, uint32_t idx, const struct lyxp_set *set)
{
    uint32_t depth = 0, start = 0;

    for ( ; ; ++idx) {
        switch (exp->tokens[idx]) {
        case LYXP_TOKEN_BRACK1:
        case LYXP_TOKEN_PAR1:
            ++depth;
            continue;
        case LYXP_TOKEN_OPER_LOG:
        case LYXP_TOKEN_OPER_EQUAL:
        case LYXP_TOKEN_OPER_NEQUAL:
            if (!depth) {
                break;
            }
            continue;
        case LYXP_TOKEN_BRACK2:
        case LYXP_TOKEN_PAR2:
            if (!depth) {
                break;
            }
            --depth;
            continue;
        default:
            continue;
        }

        if (start) {
            return cam_uses_context(exp, start, idx, cam_one_parent(set)) ? 0 : start;
        } else if (exp->tokens[idx] == LYXP_TOKEN_BRACK2) {
            return 0;
        } else if (exp->tokens[idx] != LYXP_TOKEN_OPER_LOG) {
            start = idx + 1;
        }
    }
}

static LY_ERR
cam_copy_set(struct lyxp_set *trg, const struct lyxp_set *src)
{
    ly_bool text = (src->type == LYXP_SET_STRING);

    if (!text || src->val.str) {
        set_fill_set(trg, src);
    }
    if ((trg->type != src->type) || (text && !trg->val.str) ||
            ((src->type == LYXP_SET_NODE_SET) && ((trg->used != src->used) || (src->ht && !trg->ht)))) {
        LOGMEM(src->ctx);
        return LY_EMEM;
    }
    return LY_SUCCESS;
}

static LY_ERR
cam_eval_operand(const struct lyxp_expr *exp, uint32_t *tok_idx, const struct lyxp_set *context, struct lyxp_set *set,
        uint32_t options)
{
    struct cam_operand *operand = context->operand;

    /* the value of a variable is evaluated with the same set */
    if (!operand || (operand->exp != exp) || (operand->start != *tok_idx)) {
        LY_CHECK_RET(cam_copy_set(set, context));
        return eval_expr_select(exp, tok_idx, LYXP_EXPR_EQUALITY, set, options);
    }

    if (!operand->end) {
        LY_CHECK_RET(cam_copy_set(set, context));
        LY_CHECK_RET(eval_expr_select(exp, tok_idx, LYXP_EXPR_EQUALITY, set, options));
        LY_CHECK_RET(cam_copy_set(&operand->value, set));
        operand->end = *tok_idx;
        return LY_SUCCESS;
    }
    *tok_idx = operand->end;
    return cam_copy_set(set, &operand->value);
}

/**
 * @brief Evaluate Predicate. Logs directly on error.
]=])
replace_once([=[
        for (i = 0; i < set->used; ++i) {
            set_init(&set2, set);
]=] [=[
        struct cam_operand operand = {.exp = exp, .start = (set->used > 1) ? cam_fixed_operand(exp, orig_exp, set) : 0};

        for (i = 0; i < set->used; ++i) {
            set_init(&set2, set);
            set2.operand = operand.start ? &operand : NULL;
]=])
replace_once([=[
            if (rc) {
                lyxp_set_free_content(&set2);
                return rc;
            }

            /* number is a proximity position */
]=] [=[
            if (rc) {
                lyxp_set_free_content(&set2);
                lyxp_set_free_content(&operand.value);
                return rc;
            }

            /* number is a proximity position */
]=])
replace_once([=[
        set_remove_nodes_none(set);

    } else if (set->type == LYXP_SET_SCNODE_SET) {
]=] [=[
        set_remove_nodes_none(set);
        lyxp_set_free_content(&operand.value);

    } else if (set->type == LYXP_SET_SCNODE_SET) {
]=])
replace_once([=[
        set_fill_set(&set2, &orig_set);
        rc = eval_expr_select(exp, tok_idx, LYXP_EXPR_EQUALITY, &set2, options);
        LY_CHECK_GOTO(rc, cleanup);
]=] [=[
        rc = cam_eval_operand(exp, tok_idx, &orig_set, &set2, options);
        LY_CHECK_GOTO(rc, cleanup);
]=])
replace_once([=[
    ly_bool reverse_axis = 0;
    struct lyxp_set set2 = {0};

    /* '[' */
]=] [=[
    ly_bool reverse_axis = 0;
    struct lyxp_set set2 = {0};

    options &= CAM_NODE_TEST - 1;

    /* '[' */
]=])
# An identity has the text with the prefix of the module that has the expression.
replace_once([=[
        *str = strdup(lyd_get_meta_value(set->val.meta[0].meta));
        if (!*str) {
]=] [=[
        LY_CHECK_RET(cam_identity_text(set, &set->val.meta[0].meta->value, str));
        if (!*str) {
            *str = strdup(lyd_get_meta_value(set->val.meta[0].meta));
        }
        if (!*str) {
]=])
replace_once([=[
    /* cast target set appropriately */
    return lyxp_set_cast(trg, type);
]=] [=[
    /* cast target set appropriately */
    trg->format = prefixes ? src->format : LY_VALUE_JSON;
    rc = lyxp_set_cast(trg, type);
    trg->format = src->format;
    return rc;
]=])
replace_once([=[
set_comp_cast(struct lyxp_set *trg, const struct lyxp_set *src, enum lyxp_set_type type, uint32_t src_idx)
{
]=] [=[
set_comp_cast(struct lyxp_set *trg, const struct lyxp_set *src, enum lyxp_set_type type, uint32_t src_idx, ly_bool prefixes)
{
    LY_ERR rc;

]=])
# A name without a prefix was read as one of the module that the node belongs to. This is
# not the module with the expression if a grouping of another module has it.
replace_once([=[
        /* unprefixed JSON identity */
        assert(set->format == LY_VALUE_JSON);
        *mod = set->cur_mod;
    }

    return LY_SUCCESS;
]=] [=[
        /* unprefixed JSON identity */
        assert(set->format == LY_VALUE_JSON);
        *mod = set->cur_mod;
    } else if (!prefixed && (set->format == LY_VALUE_SCHEMA_RESOLVED)) {
        own = lys_find_module(set->ctx, NULL, NULL, 0, set->format, set->prefix_data);
        *mod = own ? own : *mod;
    }

    return LY_SUCCESS;
]=])
replace_once([=[
    LY_CHECK_RET(moveto_resolve_module(qname, qname_len, set, set->cur_node ? set->cur_node->schema : NULL, mod));
    if (!*mod) {
]=] [=[
    ly_bool prefixed = ly_strnchr(*qname, ':', *qname_len) != NULL;
    const struct lys_module *own;

    LY_CHECK_RET(moveto_resolve_module(qname, qname_len, set, set->cur_node ? set->cur_node->schema : NULL, mod));
    if (!*mod) {
]=])
# The result of a function is text like that of a node. Only a literal in the expression
# can name an identity without its prefix, and string() of one is the same literal.
replace_once([=[
        rc = xpath_func(args, arg_count, set, options);
]=] [=[
        rc = xpath_func(args, arg_count, set, options);
        if (!rc && (set->type == LYXP_SET_STRING) && (xpath_func != &xpath_string)) {
            cam_set_text(set);
        }
]=])
# The own module has no prefix for names without one, which name() printed as "(null)".
replace_once("ly_get_prefix(mod, set->format, set->prefix_data), name);" "cam_module_prefix(set, mod), name);")

# The search by hash checks the condition of the child only.
replace_once("(axis == LYXP_AXIS_CHILD) && !all_desc &&
            (set->type == LYXP_SET_NODE_SET)) {"
             "(axis == LYXP_AXIS_CHILD) && !all_desc &&
            (set->type == LYXP_SET_NODE_SET) && !(options & CAM_CHECK_PARENTS)) {")

# The value of an element is the text of the nodes below it (XPath 1.0, section 5.2), but
# it had indentation, line breaks and the tags of anydata in it. Wait for the nodes that
# have text and whose condition is still open. Conditions inside anydata and mounted data
# are not resolved together with the rest, so there is nothing to wait for.
replace_once([=[
 * @param[in] indent Current indent.
]=] "")
replace_once("cast_string_recursive(node, set, 0, str, &used, &size)" "cast_string_recursive(node, set, str, &used, &size)")
replace_range([=[
static LY_ERR
cast_string_recursive(]=] [=[
/**
 * @brief Cast an element into a string.
]=] [=[
/* Whether a node or a node below it has text that the expression can access. */
static ly_bool
cam_has_text(const struct lyd_node *node, const struct lyxp_set *set)
{
    const struct lyd_node *child;
    const char *value;

    if (cam_when_hides(set, node) ||
            ((set->root_type == LYXP_NODE_ROOT_CONFIG) && node->schema && (node->schema->flags & LYS_CONFIG_R))) {
        return 0;
    } else if (node->schema && (node->schema->nodetype & LYD_NODE_ANY) && !lyd_child_any(node)) {
        value = ((const struct lyd_node_any *)node)->value;
        return value && value[0];
    } else if (node->schema ? (node->schema->nodetype & LYD_NODE_TERM) : !lyd_child(node)) {
        value = lyd_get_value(node);
        return !value || value[0];
    }
    LY_LIST_FOR(lyd_child_any(node), child) {
        if (cam_has_text(child, set)) {
            return 1;
        }
    }
    return 0;
}

/* The prefix of a module in the expression, or its name if it has none. */
static const char *
cam_module_prefix(const struct lyxp_set *set, const struct lys_module *mod)
{
    const struct lysc_prefix *prefixes = set->prefix_data;
    LY_ARRAY_COUNT_TYPE u;

    if (set->format == LY_VALUE_SCHEMA_RESOLVED) {
        LY_ARRAY_FOR(prefixes, u) {
            if ((prefixes[u].mod == mod) && prefixes[u].prefix) {
                return prefixes[u].prefix;
            }
        }
    }
    return mod->name;
}

/* Get the text of an identity, which has the prefix that the module of the expression
 * uses (RFC 7950, section 9.10.3). There is none for a value of another type. */
static LY_ERR
cam_identity_text(const struct lyxp_set *set, struct lyd_value *value, char **text)
{
    int len;

    *text = NULL;
    value = cam_union_value(value);
    if ((set->format != LY_VALUE_SCHEMA_RESOLVED) || (value->realtype->basetype != LY_TYPE_IDENT)) {
        return LY_SUCCESS;
    }
    len = asprintf(text, "%s:%s", cam_module_prefix(set, value->ident->module), value->ident->name);
    LY_CHECK_ERR_RET(len == -1, *text = NULL; LOGMEM(set->ctx), LY_EMEM);
    return LY_SUCCESS;
}

static LY_ERR
cast_string_recursive(const struct lyd_node *node, struct lyxp_set *set, char **str, uint32_t *used, uint32_t *size)
{
    const struct lyd_node *child = NULL;
    enum lyxp_node_type child_type = 0;
    const char *value;
    char *text = NULL;
    LY_ERR rc;

    if (!node) {
        while (!moveto_axis_node_next(&child, &child_type, NULL, set->root_type, LYXP_AXIS_CHILD, set)) {
            LY_CHECK_RET(cast_string_recursive(child, set, str, used, size));
        }
        return LY_SUCCESS;
    }

    if (!cam_has_text(node, set)) {
        return LY_SUCCESS;
    }
    if (set->when_wait && (node != set->when_node) && node->schema && lysc_has_when(node->schema) &&
            !(node->flags & LYD_WHEN_TRUE) && (cam_validated_in(node) == cam_validated_in(set->when_node))) {
        return LY_EINCOMPLETE;
    }

    if (lyd_child_any(node)) {
        LY_LIST_FOR(lyd_child_any(node), child) {
            LY_CHECK_RET(cast_string_recursive(child, set, str, used, size));
        }
        return LY_SUCCESS;
    }

    if (node->schema && (node->schema->nodetype & LYD_NODE_ANY)) {
        value = ((const struct lyd_node_any *)node)->value;
    } else {
        LY_CHECK_RET(node->schema ? cam_identity_text(set, &((struct lyd_node_term *)node)->value, &text) : LY_SUCCESS,
                LY_EMEM);
        value = text ? text : lyd_get_value(node);
    }
    LY_CHECK_ERR_RET(!value, LOGMEM(set->ctx), LY_EMEM);
    rc = cast_string_realloc(set->ctx, strlen(value), str, used, size);
    if (!rc) {
        strcpy(*str + (*used - 1), value);
        *used += strlen(value);
    }
    free(text);
    return rc;
}

]=])
# A string has the digits that identify a number, not one decimal. Text is only
# a number if XPath can write it, which leaves out "1e3", "+1" and "inf".
# Rounding used a cast to an integer, which goes toward zero.
replace_range([=[
static long double
cast_string_to_number(const char *str)
]=]
              [=[
/**
 * @brief Callback for checking value equality.
]=] [=[
static double
cast_string_to_number(const char *str)
{
    static const char *digits = "0123456789", *space = " \t\r\n";
    const char *end;
    size_t whole, fraction = 0;

    str += strspn(str, space);
    end = (*str == '-') ? str + 1 : str;
    whole = strspn(end, digits);
    end += whole;
    if (*end == '.') {
        fraction = strspn(end + 1, digits);
        end += fraction + 1;
    }
    if ((!whole && !fraction) || end[strspn(end, space)]) {
        return NAN;
    }
    return strtod(str, NULL);
}

/* The shortest decimal that reads back as the same number. */
static LY_ERR
cam_number_to_string(const struct lyxp_set *set, char **str)
{
    double num = set->val.num;
    int decimals;
    char *digit;

    for (decimals = 0; ; ++decimals) {
        if (asprintf(str, "%.*f", decimals, num) == -1) {
            LOGMEM_RET(set->ctx);
        }
        if (strtod(*str, NULL) == num) {
            return LY_SUCCESS;
        }

        /* The nearest decimal can be on the side where the next number is
         * closer. Try the one after it, too. */
        digit = *str + strlen(*str) - 1;
        while ((digit > *str) && ((*digit == '9') || (*digit == '.'))) {
            if (*digit == '9') {
                *digit = '0';
            }
            --digit;
        }
        if ((*digit >= '0') && (*digit < '9')) {
            ++(*digit);
            if (strtod(*str, NULL) == num) {
                return LY_SUCCESS;
            }
        }
        free(*str);
    }
}

]=])
replace_once([=[
            } else if ((long long)set->val.num == set->val.num) {
                if (asprintf(&str, "%lld", (long long)set->val.num) == -1) {
                    LOGMEM_RET(set->ctx);
                }
                set->val.str = str;
            } else {
                if (asprintf(&str, "%03.1Lf", set->val.num) == -1) {
                    LOGMEM_RET(set->ctx);
                }
                set->val.str = str;
            }
]=] [=[
            } else {
                LY_CHECK_RET(cam_number_to_string(set, &str));
                set->val.str = str;
            }
]=])
replace_once([=[
        } else if ((long long)set->val.num == set->val.num) {
            if (asprintf(&str, "%lld", (long long)set->val.num) == -1) {
                str = NULL;
            }
        } else {
            if (asprintf(&str, "%03.1Lf", set->val.num) == -1) {
]=] [=[
        } else {
            if (asprintf(&str, "%.17g", set->val.num) == -1) {
]=])
replace_once([=[
        errno = 0;
        num = strtold(&exp->expr[exp->tok_pos[*tok_idx]], &endptr);
        if (errno) {
            LOGVAL_XPATH(set, options, LY_VCODE_XP_INTOK, "Unknown", &exp->expr[exp->tok_pos[*tok_idx]]);
            LOGVAL_XPATH(set, options, LYVE_XPATH, "Failed to convert \"%.*s\" into a long double (%s).",
                    (int)exp->tok_len[*tok_idx], &exp->expr[exp->tok_pos[*tok_idx]], strerror(errno));
            return LY_EVALID;
        } else if (]=] [=[
        num = strtod(&exp->expr[exp->tok_pos[*tok_idx]], &endptr);
        if (]=])
replace_once("into a long double." "into a number.")
replace_once([=[
    if ((long long)args[0]->val.num != args[0]->val.num) {
        set_fill_number(set, ((long long)args[0]->val.num) + 1);
    } else {
        set_fill_number(set, args[0]->val.num);
    }
]=] [=[
    set_fill_number(set, ceil(args[0]->val.num));
]=])
replace_once([=[
    if (isfinite(args[0]->val.num)) {
        set_fill_number(set, (long long)args[0]->val.num);
    }
]=] [=[
    set_fill_number(set, floor(args[0]->val.num));
]=])
replace_once([=[
    /* cover only the cases where floor can't be used */
    if ((args[0]->val.num == -0.0f) || ((args[0]->val.num < 0) && (args[0]->val.num >= -0.5))) {
        set_fill_number(set, -0.0f);
    } else {
        args[0]->val.num += 0.5;
        rc = xpath_floor(args, 1, args[0], options);
        LY_CHECK_RET(rc);
        set_fill_number(set, args[0]->val.num);
    }
]=] [=[
    /* adding a half first could round up on its own */
    double num = floor(args[0]->val.num);

    if (args[0]->val.num - num >= 0.5) {
        ++num;
    }
    set_fill_number(set, copysign(num, args[0]->val.num));
]=])
replace_once([=[
    long double num;
    char *str;
    uint32_t i;
    struct lyxp_set set_item;
]=] [=[
    double num;
    char *str;
    uint32_t i;
    struct lyxp_set set_item;
]=])
replace_once("if ((long long)set2.val.num == orig_pos) {" "if (set2.val.num == orig_pos) {")

# Next to a boolean, a node set is one value and not a value for each node. An
# empty one is equal to false().
replace_once([=[
    /* iterative evaluation with node-sets */
    if ((set1->type == LYXP_SET_NODE_SET) || (set2->type == LYXP_SET_NODE_SET)) {
]=] [=[
    if ((set1->type == LYXP_SET_NODE_SET) && (set2->type == LYXP_SET_BOOLEAN)) {
        LY_CHECK_RET(lyxp_set_cast(set1, LYXP_SET_BOOLEAN));
    } else if ((set1->type == LYXP_SET_BOOLEAN) && (set2->type == LYXP_SET_NODE_SET)) {
        LY_CHECK_RET(lyxp_set_cast(set2, LYXP_SET_BOOLEAN));
    }

    /* iterative evaluation with node-sets */
    if ((set1->type == LYXP_SET_NODE_SET) || (set2->type == LYXP_SET_NODE_SET)) {
]=])
# One pair of nodes is enough for a comparison, so a value that is not known yet
# matters only if no other pair decides. There is no pair with an empty set, and
# nothing is equal to NaN, less or greater.
replace_once("static LY_ERR
moveto_op_comp(struct lyxp_set *set1, struct lyxp_set *set2, const char *op, ly_bool *result)
{"
             "/* Whether the operand alone decides the comparison with a node set. */
static ly_bool
cam_decides(const struct lyxp_set *set, const char *op)
{
    if (set->type == LYXP_SET_NODE_SET) {
        return !set->used;
    } else if (set->type == LYXP_SET_NUMBER) {
        return isnan(set->val.num);
    }
    /* text is only compared as a number for the order */
    return (set->type == LYXP_SET_STRING) && (op[0] != '=') && (op[0] != '!') &&
           isnan(cast_string_to_number(set->val.str));
}

/* Whether no node has a number for its text. One that is not known can be one. */
static ly_bool
cam_only_nan(const struct lyxp_set *set)
{
    struct lyxp_set item = {0};
    uint32_t i;
    ly_bool nan;
    LY_ERR rc;

    for (i = 0; i < set->used; ++i) {
        rc = set_comp_cast(&item, set, LYXP_SET_NUMBER, i, 0);
        nan = !rc && isnan(item.val.num);
        lyxp_set_free_content(&item);
        LY_CHECK_RET(!nan, 0);
    }
    return 1;
}

static LY_ERR
moveto_op_comp(struct lyxp_set *set1, struct lyxp_set *set2, const char *op, ly_bool *result)
{")
replace_once([=[
    /* iterative evaluation with node-sets */
    if ((set1->type == LYXP_SET_NODE_SET) || (set2->type == LYXP_SET_NODE_SET)) {
        if (set1->type == LYXP_SET_NODE_SET) {
]=] [=[
    /* iterative evaluation with node-sets */
    if ((set1->type == LYXP_SET_NODE_SET) || (set2->type == LYXP_SET_NODE_SET)) {
        ly_bool pending = 0;

        if (cam_decides(set1, op) || cam_decides(set2, op)) {
            /* false for an empty set, or the same for every value */
            *result = (op[0] == '!') && ((set1->type != LYXP_SET_NODE_SET) || set1->used) &&
                    ((set2->type != LYXP_SET_NODE_SET) || set2->used);
            return LY_SUCCESS;
        }
        if (set1->type == LYXP_SET_NODE_SET) {
]=])
foreach(item IN ITEMS "set1, i, set2, op, 0" "set2, i, set1, op, 1")
    replace_once("                LY_CHECK_RET(moveto_op_comp_item(${item}, result));"
                 "                rc = moveto_op_comp_item(${item}, result);
                if (rc == LY_EINCOMPLETE) {
                    pending = 1;
                    continue;
                }
                LY_CHECK_RET(rc);")
endforeach()
replace_once([=[
        /* false for all the nodes */
        *result = 0;
        return LY_SUCCESS;
]=] [=[
        /* false for all the nodes */
        *result = 0;
        if (pending && (op[0] != '=') && (op[0] != '!') && (set1->type == set2->type) &&
                (cam_only_nan(set1) || cam_only_nan(set2))) {
            pending = 0;
        }
        return pending ? LY_EINCOMPLETE : LY_SUCCESS;
]=])

# String functions count characters, not bytes.
replace_once([=[
/**
 * @brief Execute the XPath string-length(string?) function. Returns LYXP_SET_NUMBER
]=] [=[
static uint32_t
cam_char_size(const char *str)
{
    uint32_t size = 1;

    while ((str[size] & 0xC0) == 0x80) {
        ++size;
    }
    return size;
}

static uint32_t
cam_char_count(const char *str)
{
    uint32_t count = 0;

    for ( ; *str; str += cam_char_size(str)) {
        ++count;
    }
    return count;
}

/**
 * @brief Execute the XPath string-length(string?) function. Returns LYXP_SET_NUMBER
]=])
replace_once("        set_fill_number(set, strlen(args[0]->val.str));" "        set_fill_number(set, cam_char_count(args[0]->val.str));")
replace_once("        set_fill_number(set, strlen(set->val.str));" "        set_fill_number(set, cam_char_count(set->val.str));")
replace_once([=[
    int64_t start;
    int32_t len;
    uint32_t str_start, str_len, pos;
    struct lysc_node_leaf *sleaf;
]=] [=[
    double first, end = INFINITY;
    const char *str, *ptr;
    uint32_t size, len = 0, pos = 0;
    struct lysc_node_leaf *sleaf;
]=])
replace_range([=[
    /* start */
    if (xpath_round(&args[1], 1, args[1], options)) {
        return -1;
    }
]=]
              [=[
/**
 * @brief Execute the XPath substring-after(string, string) function.]=] [=[
    rc = xpath_round(&args[1], 1, args[1], options);
    LY_CHECK_RET(rc);
    first = args[1]->val.num;
    if (arg_count == 3) {
        rc = xpath_round(&args[2], 1, args[2], options);
        LY_CHECK_RET(rc);
        end = first + args[2]->val.num;
    }

    /* no position compares to NaN */
    str = args[0]->val.str;
    for (ptr = str; *ptr && ((arg_count == 2) || (pos + 1 < end)); ptr += size) {
        size = cam_char_size(ptr);
        ++pos;
        if (pos >= first) {
            if (!len) {
                str = ptr;
            }
            len += size;
        }
    }

    set_fill_string(set, str, len);
    return LY_SUCCESS;
}

]=])
replace_once([=[
    uint32_t i, j, new_used;
    char *new;
    ly_bool have_removed;
]=] [=[
    const char *str, *from, *to, *chr;
    uint32_t size, len, new_used = 0;
    char *new;
]=])
replace_range([=[
    new = malloc((strlen(args[0]->val.str) + 1) * sizeof(char));
    LY_CHECK_ERR_RET(!new, LOGMEM(set->ctx), LY_EMEM);
    new_used = 0;

    have_removed = 0;
]=]
              [=[
    lyxp_set_free_content(set);
    set->type = LYXP_SET_STRING;
    set->val.str = new;
]=] [=[
    /* every character can become the longest one */
    size = 1;
    for (to = args[2]->val.str; *to; to += cam_char_size(to)) {
        size = (cam_char_size(to) > size) ? cam_char_size(to) : size;
    }
    new = malloc(strlen(args[0]->val.str) * size + 1);
    LY_CHECK_ERR_RET(!new, LOGMEM(set->ctx), LY_EMEM);

    for (str = args[0]->val.str; *str; str += size) {
        size = cam_char_size(str);
        chr = str;
        len = size;

        to = args[2]->val.str;
        for (from = args[1]->val.str; *from; from += cam_char_size(from)) {
            uint32_t to_size = *to ? cam_char_size(to) : 0;

            if ((cam_char_size(from) == size) && !strncmp(from, str, size)) {
                /* replaced, or removed if there is no replacement */
                chr = to;
                len = to_size;
                break;
            }
            to += to_size;
        }
        memcpy(new + new_used, chr, len);
        new_used += len;
    }
    new[new_used] = '\0';

]=])
# A single tab or line break was kept.
replace_once("            if ((i == 0) || space_before || (!set->val.str[i + 1])) {"
             "            if ((i == 0) || space_before || (!set->val.str[i + 1]) || (set->val.str[i] != ' ')) {")
replace_once([=[
        /* it's enough, at least one character will go, makes space for ending '\0' */
        new = malloc(strlen(set->val.str) * sizeof(char));
]=] [=[
        new = malloc(strlen(set->val.str) + 1);
]=])

# A node that another module adds to a top-level choice is not one of the nodes of
# its own module.
string(REPLACE "scnode->module->compiled" "lysc_owner_module(scnode)->compiled" source "${source}")
string(REPLACE "(*iter)->module->compiled" "lysc_owner_module(*iter)->compiled" source "${source}")
replace_once([=[
    const struct lysc_node *node = NULL;

    assert(mod && mod->implemented);

    while ((node = lys_getnext(node, parent, mod->compiled, options))) {
        /* check module */
        if (node->module != mod) {
            continue;
        }

        /* check name */
        if (!ly_strncmp(node->name, name, name_len)) {
            return node;
        }
    }

    return NULL;
}
]=] [=[
    assert(mod && mod->implemented);

    return cam_find_schema(parent, mod, name, name_len, options);
}
]=])
# The content of anydata is data of its own (RFC 7950 section 7.10). An absolute path from
# there went to the nodes outside of it.
replace_once([=[
const struct lyd_node *
lyxp_node_first_doc_root_child(const struct lyd_node *cur_node, const struct lyd_node *tree)
{
]=] [=[
/* The top-level node above the node in the data that it is in. */
static const struct lyd_node *
cam_top_node(const struct lyd_node *node)
{
    while (node->parent && !(node->parent->schema && (node->parent->schema->nodetype & LYD_NODE_ANY))) {
        node = node->parent;
    }
    return node;
}

const struct lyd_node *
lyxp_node_first_doc_root_child(const struct lyd_node *cur_node, const struct lyd_node *tree)
{
]=])
replace_once([=[
        /* search in all the trees */
        first = lyd_first_sibling(top_node);
]=] [=[
        /* search in all the trees */
        first = lyd_first_sibling(cam_top_node(cur_node));
]=])
replace_once([=[
        while (tree->parent) {
            tree = tree->parent;
        }
        tree = lyd_first_sibling(tree);
]=] [=[
        while (tree->parent) {
            tree = tree->parent;
        }
        if (cur_node && cam_top_node(cur_node)->parent) {
            tree = cam_top_node(cur_node);
        }
        tree = lyd_first_sibling(tree);
]=])
file(WRITE "${xpath}" "${source}")

# Implicit nodes were added, and their conditions resolved, for each module and
# each top-level node separately. Add all of them first, because a condition can
# depend on another top-level node.
set(new "${directory}/tree_data_new.c")
file(SHA256 "${new}" digest)
if(NOT digest STREQUAL "0816c1481e7bd0a9f5f4ccdeea2d4cf898bf71607346afdc8eaf654e47d18a3b")
    message(FATAL_ERROR "Review the libyang implicit node workaround for this version")
endif()
file(READ "${new}" source)
# Preserve LYD_VALHINT_EMPTY (JSON null vs {}) when copying an empty anyxml/anydata value,
# mark XML-parsed anydata via 0x00800000u in hints, and allow empty opaque member names inside JSON anyxml objects.
replace_once([=[
    if (schema->nodetype == LYS_ANYDATA) {
        /* anydata */
        if (value) {
            /* parse as a data tree */
            if ((r = lyd_create_any_datatree(schema->module->ctx, value, 1, &tree))) {
]=] [=[
    if (schema->nodetype == LYS_ANYDATA) {
        /* anydata */
        if (value) {
            const char *cam_p;

            for (cam_p = value; isspace((unsigned char)*cam_p); ++cam_p) {}
            if (*cam_p == '<') {
                hints |= 0x00800000u;
            }
            /* parse as a data tree */
            if ((r = lyd_create_any_datatree(schema->module->ctx, value, 1, &tree))) {
]=])
replace_once([=[
    if (value && ((trg->schema->nodetype == LYS_ANYDATA) || !(hints & 0x0FFF))) {
        /* try to parse as a data tree */
        if (!lyd_create_any_datatree(LYD_CTX(trg), value, 0, &node)) {
            /* use the parsed data tree */
            use_value = 1;
            child = node;
        }
    }
]=] [=[
    if (value && ((trg->schema->nodetype == LYS_ANYDATA) || !(hints & 0x0FFF))) {
        /* try to parse as a data tree */
        if (!lyd_create_any_datatree(LYD_CTX(trg), value, 0, &node)) {
            if (trg->schema->nodetype == LYS_ANYDATA) {
                const char *cam_p;

                for (cam_p = value; isspace((unsigned char)*cam_p); ++cam_p) {}
                if (*cam_p == '<') {
                    hints |= 0x00800000u;
                }
            }
            /* use the parsed data tree */
            use_value = 1;
            child = node;
        }
    }
]=])
replace_once([=[
    if (!child && !value) {
        /* only free value in this case */
        return LY_SUCCESS;
    }
]=] [=[
    t->hints = hints;
    if (!child && !value) {
        /* only free value in this case */
        return LY_SUCCESS;
    }
]=])
replace_once([=[
    assert(ctx && name && name_len && format);

    if (format == LY_VALUE_LYB) {
]=] [=[
    assert(ctx && name && format);

    if (!name_len) {
        name = "";
    }
    if (format == LY_VALUE_LYB) {
]=])
# A newly created opaque node from lyd_new_path2 is new data until validation checks it.
replace_once([=[
        if (p[path_idx].ext) {
            node->flags |= LYD_EXT;
        }
]=] [=[
        if (!node->schema) {
            node->flags |= LYD_NEW;
        }
        if (p[path_idx].ext) {
            node->flags |= LYD_EXT;
        }
]=])
# The value of a leaf-list entry becomes a predicate to find it.
replace_once([=[
                r = lyd_value_validate3(schema, value, LYPLG_BITS2BYTES(value_size_bits), format, NULL, LYD_HINT_DATA,
                        NULL, 0, NULL, &canon);
]=] [=[
                LY_ARRAY_NEW_RET(schema->module->ctx, path[u].predicates, pred, LY_EMEM);
                r = cam_compile_key(schema, value, LYPLG_BITS2BYTES(value_size_bits), format, NULL, 0, pred);
]=])
replace_once([=[
                /* store the new predicate so that it is used when searching for this instance */
                LY_ARRAY_NEW_RET(schema->module->ctx, path[u].predicates, pred, LY_EMEM);
                pred->type = LY_PATH_PREDTYPE_LEAFLIST;
                pred->value = canon;
]=] [=[
                /* store the new predicate so that it is used when searching for this instance */
                pred->type = LY_PATH_PREDTYPE_LEAFLIST;
]=])
replace_once([=[
    LY_ARRAY_COUNT_TYPE u, new_count;
    const char *canon;
    int create = 0;
]=] [=[
    LY_ARRAY_COUNT_TYPE u, new_count;
    int create = 0;
]=])
# The type of a key can depend on the data, so create it from the text in the path.
replace_once([=[
        ret = lyd_create_term(predicates[u].key, NULL, value, strlen(value) * 8, 1, store_only, NULL, LY_VALUE_JSON,
                NULL, LYD_HINT_DATA, NULL, &key);
]=] [=[
        if (predicates[u].typed) {
            ret = cam_create_key(predicates[u].key, &predicates[u], store_only, &key);
        } else {
            ret = lyd_create_term(predicates[u].key, NULL, value, strlen(value) * 8, 1, store_only, NULL, LY_VALUE_JSON,
                    NULL, LYD_HINT_DATA, NULL, &key);
        }
]=])
replace_once([=[
            /* create a leaf-list instance */
            if (val) {
]=] [=[
            /* create a leaf-list instance */
            if (val && p[path_idx].predicates[0].typed) {
                LY_CHECK_GOTO(ret = cam_create_key(schema, &p[path_idx].predicates[0], store_only, &node), cleanup);
            } else if (val) {
]=])
# A leaf-list entry with the value of a default stayed a default, so it was not printed. It is
# a new entry, so it is the last one if the user orders them. The path has its value.
replace_once([=[
    switch (node->schema->nodetype) {
    case LYS_CONTAINER:
    case LYS_NOTIF:
]=] [=[
    switch (node->schema->nodetype) {
    case LYS_CONTAINER:
        for (last = node; last; last = lyd_parent(last)) {
            if (last->schema && (last->schema->nodetype == LYS_CONTAINER)) {
                last->flags &= ~CAM_IMPLICIT_CONT;
            }
        }
        LY_CHECK_RET(cam_promote_anyxml_meta(node));
        *new_parent = NULL;
        *new_node = NULL;
        break;
    case LYS_NOTIF:
]=])
replace_once([=[
    if (!ret) {
        /* set out params only on success */
]=] [=[
    if (!ret) {
        for (iter = nnode; iter; iter = lyd_parent(iter)) {
            if (iter->schema && (iter->schema->nodetype == LYS_CONTAINER)) {
                iter->flags &= ~CAM_IMPLICIT_CONT;
            }
        }
        /* set out params only on success */
]=])
replace_once([=[
        if (!lysc_is_dup_inst_list(node->schema)) {
            /* if it exists, there is nothing to update */
]=] [=[
        if (!lysc_is_dup_inst_list(node->schema) && (node->flags & LYD_DEFAULT)) {
            node->flags &= ~(LYD_DEFAULT | LYD_WHEN_TRUE | CAM_CHECKED);
            node->flags |= LYD_NEW;
            lyd_np_cont_dflt_del(node->parent);
            for (last = node; last->next && (last->next->schema == node->schema); last = last->next) {}
            if ((last != node) && lysc_is_userordered(node->schema)) {
                LY_CHECK_RET(lyd_insert_after(last, node));
            }
            *new_parent = node;
            *new_node = node;
            break;
        } else if (!lysc_is_dup_inst_list(node->schema)) {
            /* if it exists, there is nothing to update */
]=])
replace_once([=[
    LY_ERR ret = LY_SUCCESS;
    struct lyd_node *new_any;
    const struct lyd_node *child;
]=] [=[
    LY_ERR ret = LY_SUCCESS;
    struct lyd_node *new_any, *last;
    const struct lyd_node *child;
]=])
# Without hints, all values were invalid, so a valid value made an opaque node too.
replace_once([=[
                r = ly_value_validate(NULL, schema, value, value_size_bits, format, NULL, 0);
            }
            if (!r) {
]=] [=[
                r = ly_value_validate(NULL, schema, value ? value : "", value_size_bits, format, NULL, LYD_HINT_DATA);
            }
            if (!r) {
]=])
replace_once([=[
                    r = ly_value_validate(NULL, schema, value, value_size_bits, format, NULL, 0);
                }
                if (r && (r != LY_EINCOMPLETE)) {
]=] [=[
                    r = ly_value_validate(NULL, schema, value ? value : "", value_size_bits, format, NULL,
                            LYD_HINT_DATA);
                }
                if (r && (r != LY_EINCOMPLETE)) {
]=])
replace_once([=[
                    r = ly_value_validate(NULL, schema, value ? value : "", value_size_bits, format, NULL, 0);
]=] [=[
                    r = ly_value_validate(NULL, schema, value ? value : "", value_size_bits, format, NULL,
                            LYD_HINT_DATA);
]=])
# Defaults are no data, so they do not prevent an opaque node. For a leaf-list, the call
# returned no error and wrote nothing. The caller removes the defaults.
replace_once([=[
LY_ERR
lyd_new_path_create(]=] [=[
/* The instance of a leaf or leaf-list at a position, without the defaults. */
static struct lyd_node *
cam_find_given(const struct lyd_node *node, uint64_t position)
{
    struct lyd_node *iter;

    LYD_LIST_FOR_INST(lyd_first_sibling(node), node->schema, iter) {
        LY_CHECK_RET(!(iter->flags & LYD_DEFAULT) && !--position, iter);
    }
    return NULL;
}

/* Whether an existing opaque sibling conflicts with creating a non-leaf node via NewPath. */
static ly_bool
cam_newpath_opaq_conflict(const struct lyd_node *cur_parent, const struct lyd_node *siblings,
        const struct lysc_node *schema, uint32_t options)
{
    const struct lyd_node *node;
    ly_bool found = 0;

    if (!schema || (schema->nodetype == LYS_LEAF)) {
        return 0;
    }
    LY_LIST_FOR(lyd_first_sibling(siblings), node) {
        if (!node->schema && cam_opaq_matches_schema(node, schema)) {
            if ((schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) && cam_is_empty_json_array_opaq(node)) {
                continue;
            }
            found = 1;
            break;
        }
    }
    if (!found) {
        return 0;
    }
    if ((schema->nodetype == LYS_LEAFLIST) && (options & LYD_NEW_PATH_OPAQ) && !cam_tree_in_anyxml(cur_parent)) {
        LY_LIST_FOR(lyd_first_sibling(siblings), node) {
            if (!node->schema && cam_opaq_matches_schema(node, schema)) {
                const struct lyd_node_opaq *o = (const struct lyd_node_opaq *)node;

                if (cam_is_empty_json_array_opaq(node)) {
                    continue;
                }
                if ((o->format == LY_VALUE_JSON) &&
                        ((o->hints & 0x00080000u) || !(o->hints & LYD_NODEHINT_LEAFLIST))) {
                    return 1;
                }
                if ((o->format == LY_VALUE_XML) && o->child) {
                    return 1;
                }
            }
        }
        return 0;
    }
    return 1;
}

LY_ERR
lyd_new_path_create(]=])
replace_once([=[
        if (r == LY_SUCCESS) {
            if (orig_count == LY_ARRAY_COUNT(p)) {
                /* the node exists, are we supposed to update it or is it just a default? */
]=] [=[
        if (!r && (orig_count == LY_ARRAY_COUNT(p)) && node->schema && (node->schema->nodetype == LYS_LEAFLIST) &&
                p[orig_count - 1].predicates && (p[orig_count - 1].predicates[0].type == LY_PATH_PREDTYPE_POSITION)) {
            /* the position is among the given entries */
            iter = cam_find_given(node, p[orig_count - 1].predicates[0].position);
            if (!iter) {
                r = LY_EINCOMPLETE;
                path_idx = orig_count - 2; /* the parent, incremented below */
            }
            node = iter ? iter : node->parent;
        }
        if (!r && (options & LYD_NEW_PATH_OPAQ) && (orig_count == LY_ARRAY_COUNT(p)) && node->schema &&
                (node->schema->nodetype & LYD_NODE_TERM) && (node->flags & LYD_DEFAULT)) {
            r = ly_value_validate(NULL, node->schema, value ? value : "", value_size_bits, format, NULL, LYD_HINT_DATA);
            if (r && (r != LY_EINCOMPLETE)) {
                if (!(iter = cam_find_given(node, 1))) {
                    /* create an opaque node */
                    path_idx = orig_count - 1;
                    node = node->parent;
                    goto create;
                }
                node = iter;
            }
            r = LY_SUCCESS;
        }
        if (r == LY_SUCCESS) {
            if (orig_count == LY_ARRAY_COUNT(p)) {
                /* the node exists, are we supposed to update it or is it just a default? */
]=])
replace_once([=[
        LYD_LIST_FOR_INST(node ? lyd_child(node) : parent, p[path_idx].node, iter) {
            ++count;
        }
]=] [=[
        LYD_LIST_FOR_INST(node ? lyd_child(node) : parent, p[path_idx].node, iter) {
            count += (iter->flags & LYD_DEFAULT) ? 0 : 1;
        }
]=])
# A leaf has one value, also if it is not valid. An update replaces it, see NewPath.
replace_once([=[
                goto next_iter;
            }

            if (options & LYD_NEW_PATH_OPAQ) {
]=] [=[
                goto next_iter;
            }
            if (!(options & LYD_NEW_PATH_UPDATE) && cam_has_opaque(cur_parent ? lyd_child_any(cur_parent) : parent, schema)) {
                LOGVAL(ctx, NULL, LYVE_REFERENCE, "Path \"%s\" already exists.", path);
                ret = LY_EEXIST;
                goto cleanup;
            }

            if (options & LYD_NEW_PATH_OPAQ) {
]=])
replace_once([=[
    /* create all the non-existing nodes in a loop */
    for ( ; path_idx < LY_ARRAY_COUNT(p); ++path_idx) {
        cur_parent = node;
        schema = p[path_idx].node;
]=] [=[
    /* a new parent has no instances */
    for (count = path_idx + 1; count < LY_ARRAY_COUNT(p); ++count) {
        if (lysc_is_dup_inst_list(p[count].node) && p[count].predicates &&
                (p[count].predicates[0].type == LY_PATH_PREDTYPE_POSITION) && (p[count].predicates[0].position > 1)) {
            LOGVAL(ctx, NULL, LYVE_REFERENCE, "Cannot create \"%s\" on position %" PRIu64 ", no instances exist.",
                    p[count].node->name, p[count].predicates[0].position);
            ret = LY_EINVAL;
            goto cleanup;
        }
    }

create:
    /* create all the non-existing nodes in a loop */
    for ( ; path_idx < LY_ARRAY_COUNT(p); ++path_idx) {
        cur_parent = node;
        schema = p[path_idx].node;

        if (cam_newpath_opaq_conflict(cur_parent, cur_parent ? lyd_child_any(cur_parent) : parent,
                schema, options)) {
            LOGVAL(ctx, NULL, LYVE_REFERENCE, "Path \"%s\" already exists.", path);
            ret = LY_EEXIST;
            goto cleanup;
        }
]=])
# The defaults of an operation are those of the side that its nodes have. The option only
# decides if it has none. The child nodes of the side are the key in the hash table, because
# another instance of the operation can have the other side.
replace_once([=[
    /* get cached getnext schema nodes */
    LY_CHECK_RET(lyd_val_getnext_get(NULL, sparent, mod, impl_opts & LYD_IMPLICIT_OUTPUT, getnext_ht, &choices, &snodes));
]=] [=[
    if (sparent && (sparent->nodetype & (LYS_RPC | LYS_ACTION))) {
        for (node = *first; node && !cam_node_side(node); node = node->next) {}
        if (node ? cam_node_side(node) == LYS_IS_OUTPUT : impl_opts & LYD_IMPLICIT_OUTPUT) {
            sparent = &((struct lysc_node_action *)sparent)->output.node;
        } else {
            sparent = &((struct lysc_node_action *)sparent)->input.node;
        }
    }
    if (impl_opts & CAM_IMPLICIT_RENEW) {
        /* after the side is known, because this can remove the last node of an operation */
        LY_CHECK_RET(cam_renew_defaults(first, mod, node_when, impl_opts, diff));
        impl_opts &= ~CAM_IMPLICIT_RENEW;
    }

    /* get cached getnext schema nodes */
    LY_CHECK_RET(lyd_val_getnext_get(NULL, sparent, mod, impl_opts & LYD_IMPLICIT_OUTPUT, getnext_ht, &choices, &snodes));
]=])
# A node found for a choice can be in a choice inside its case. The other defaults of
# the outer case were left out.
replace_once([=[
        } else if (node) {
            /* create any default data in the existing case */
            assert(node->schema->parent->nodetype == LYS_CASE);
            LY_CHECK_RET(lyd_new_implicit(parent, first, node->schema->parent, NULL, node_when, node_types,
]=] [=[
        } else if (schema) {
            /* create any default data in the existing case */
            for (scase = schema->parent; scase->parent != snode; scase = scase->parent) {}
            LY_CHECK_RET(lyd_new_implicit(parent, first, scase, NULL, node_when, node_types,
]=])
# An opaque node with an invalid value is the value of the node. With a default too, JSON
# has the name twice.
replace_once([=[
            if (!(snode->flags & LYS_PRESENCE) && lyd_find_sibling_val(*first, snode, NULL, 0, NULL)) {
]=] [=[
            if (!(snode->flags & LYS_PRESENCE) && lyd_find_sibling_val(*first, snode, NULL, 0, NULL) &&
                    !cam_has_opaque(*first, snode)) {
]=])
replace_once([=[
                /* create default NP container */
                LY_CHECK_RET(lyd_create_inner(snode, &node));
                node->flags = LYD_DEFAULT | (lysc_has_when(snode) ? LYD_WHEN_TRUE : 0);
]=] [=[
                /* create default NP container */
                LY_CHECK_RET(lyd_create_inner(snode, &node));
                node->flags = LYD_DEFAULT | CAM_IMPLICIT_CONT | (lysc_has_when(snode) ? LYD_WHEN_TRUE : 0);
]=])
replace_once([=[
            if (!(impl_opts & LYD_IMPLICIT_NO_DEFAULTS) && ((struct lysc_node_leaf *)snode)->dflt.str &&
                    lyd_find_sibling_val(*first, snode, NULL, 0, NULL)) {
]=] [=[
            if (!(impl_opts & LYD_IMPLICIT_NO_DEFAULTS) && ((struct lysc_node_leaf *)snode)->dflt.str &&
                    lyd_find_sibling_val(*first, snode, NULL, 0, NULL) && !cam_has_opaque(*first, snode)) {
]=])
replace_once([=[
            if (!(impl_opts & LYD_IMPLICIT_NO_DEFAULTS) && ((struct lysc_node_leaflist *)snode)->dflts &&
                    lyd_find_sibling_val(*first, snode, NULL, 0, NULL)) {
]=] [=[
            if (!(impl_opts & LYD_IMPLICIT_NO_DEFAULTS) && ((struct lysc_node_leaflist *)snode)->dflts &&
                    lyd_find_sibling_val(*first, snode, NULL, 0, NULL) && !cam_has_opaque(*first, snode)) {
]=])
replace_once([=[
        node = lys_getnext_data(NULL, *first, NULL, snode, NULL);
        if (!node && ((struct lysc_node_choice *)snode)->dflt) {
]=] [=[
        node = NULL;
        last = NULL;
        do {
            node = lys_getnext_data(node, *first, &last, snode, NULL);
        } while (node && ((node->flags & LYD_DEFAULT) || cam_is_gone(node)));
        schema = node ? node->schema : cam_opaque_case(*first, snode, NULL);
        if (!schema && ((struct lysc_node_choice *)snode)->dflt) {
]=])
replace_once([=[
    const struct lysc_node *snode, **choices, **snodes;
    struct lyd_node *node = NULL;
    struct lysc_value *dflts;
]=] [=[
    const struct lysc_node *snode, *schema, *scase, *last, **choices, **snodes;
    struct lyd_node *node = NULL;
    struct lysc_value *dflts;
]=])
replace_once([=[
    const struct lys_module *mod;
    struct lyd_node *d = NULL;
    uint32_t i = 0;
    LY_ERR rc = LY_SUCCESS;
]=] [=[
    const struct lys_module *mod;
    struct lyd_node *root, *node;
    struct ly_set node_when = {0};
    struct ly_ht *getnext_ht = NULL;
    uint32_t i = 0;
    LY_ERR rc = LY_SUCCESS;
]=])
replace_once([=[
        LY_CHECK_GOTO(rc = lyd_new_implicit_module(tree, mod, implicit_options, diff ? &d : NULL), cleanup);
        if (d) {
            /* merge into one diff */
            lyd_insert_sibling(*diff, d, diff);

            d = NULL;
        }
    }

cleanup:
]=] [=[
        /* the hash table is for the top-level nodes of one module */
        lyd_val_getnext_ht_free(getnext_ht);
        getnext_ht = NULL;
        LY_CHECK_GOTO(rc = lyd_val_getnext_ht_new(&getnext_ht), cleanup);
        LY_CHECK_GOTO(rc = lyd_new_implicit(NULL, tree, NULL, mod, &node_when, NULL, NULL, implicit_options,
                getnext_ht, diff), cleanup);
    }

    LY_LIST_FOR(*tree, root) {
        LYD_TREE_DFS_BEGIN(root, node) {
            if (node->schema && (node->schema->nodetype & LYD_NODE_INNER)) {
                LY_CHECK_GOTO(rc = lyd_new_implicit(node, lyd_node_child_p(node), NULL, NULL, &node_when, NULL, NULL,
                        implicit_options, getnext_ht, diff), cleanup);
            }
            LYD_TREE_DFS_END(root, node);
        }
    }

    /* resolve when and remove any invalid defaults */
    rc = lyd_validate_unres(tree, NULL, 0, &node_when, LYXP_IGNORE_WHEN, NULL, NULL, NULL,
            (implicit_options & LYD_IMPLICIT_NO_STATE) ? LYD_VALIDATE_NO_STATE : 0, diff);

cleanup:
    ly_set_erase(&node_when, NULL);
    lyd_val_getnext_ht_free(getnext_ht);
]=])
# The data can have changed since they got defaults. A container that stays has none if its case
# has ended, and no node has some if its condition is false (RFC 7950 section 7.6.1).
replace_once([=[
        LY_CHECK_GOTO(rc = lyd_new_implicit(NULL, tree, NULL, mod, &node_when, NULL, NULL, implicit_options,
                getnext_ht, diff), cleanup);
]=] [=[
        LY_CHECK_GOTO(rc = lyd_new_implicit(NULL, tree, NULL, mod, &node_when, NULL, NULL,
                implicit_options | CAM_IMPLICIT_RENEW, getnext_ht, diff), cleanup);
]=])
replace_once([=[
                LY_CHECK_GOTO(rc = lyd_new_implicit(node, lyd_node_child_p(node), NULL, NULL, &node_when, NULL, NULL,
                        implicit_options, getnext_ht, diff), cleanup);
            }
]=] [=[
                if (!(node->flags & LYD_DEFAULT) && lysc_has_when(node->schema) && (LYD_CTX(node) == ctx)) {
                    LY_CHECK_GOTO(rc = cam_assume_when(node, &node_when), cleanup);
                }
                LY_CHECK_GOTO(rc = cam_has_no_defaults(node, (implicit_options & LYD_IMPLICIT_NO_STATE) ? 1 : 0,
                        &LYD_TREE_DFS_continue), cleanup);
                if (!LYD_TREE_DFS_continue) {
                    LY_CHECK_GOTO(rc = lyd_new_implicit(node, lyd_node_child_p(node), NULL, NULL, &node_when, NULL, NULL,
                            implicit_options | CAM_IMPLICIT_RENEW, getnext_ht, diff), cleanup);
                }
            }
]=])
replace_once([=[
        /* remove dflt flag */
        term->flags &= ~LYD_DEFAULT;
]=] [=[
        /* remove dflt flag, and it is a new node */
        term->flags &= ~(LYD_DEFAULT | LYD_WHEN_TRUE | CAM_CHECKED);
        term->flags |= LYD_NEW;
]=])
# So is a node with another value (and clear any stale yang:cam_json_raw spelling).
# Inside anyxml, update leaf-list values and list keys in place so array order and untouched
# descendant raw spellings/order are preserved.
replace_once([=[
    if (!LYD_NODE_IS_ALONE(target) && lyds_is_supported(target)) {
]=] [=[
    if (!cam_tree_in_anyxml(lyd_parent(target)) && !LYD_NODE_IS_ALONE(target) && lyds_is_supported(target)) {
]=])
replace_once([=[
        /* unlink hash */
        lyd_unlink_hash(target);
]=] [=[
        if (cam_tree_in_anyxml(lyd_parent(target)) && target->schema && !lysc_is_dup_inst_list(target->schema)) {
            struct lyd_value cam_old_val = term->value;
            uint32_t cam_old_thash = target->hash, cam_old_khash = term->hash;
            const struct lyd_node *cam_sib;
            ly_bool cam_dup = 0;

            term->value = *val;
            if ((struct lyd_node *)term != target) {
                lyd_hash((struct lyd_node *)term);
            }
            lyd_hash(target);
            LY_LIST_FOR(lyd_first_sibling(target), cam_sib) {
                if ((cam_sib == target) || (cam_sib->schema != target->schema)) {
                    continue;
                }
                if ((cam_sib->flags & LYD_DEFAULT) && !cam_node_has_printable_meta(cam_sib)) {
                    continue;
                }
                if (!lyd_compare_single(cam_sib, target, 0)) {
                    cam_dup = 1;
                    break;
                }
            }
            term->value = cam_old_val;
            term->hash = cam_old_khash;
            target->hash = cam_old_thash;
            if (cam_dup) {
                if (use_val) {
                    schema_type_plg->free(LYD_CTX(term), val);
                }
                LOGVAL(LYD_CTX(term), target, LY_VCODE_DUP, target->schema->name);
                return LY_EVALID;
            }
        }
        /* unlink hash */
        lyd_unlink_hash(target);
]=])
replace_once([=[
        /* update hash */
        lyd_hash(target);

        /* reinsert hash */
        LY_CHECK_RET(lyd_insert_hash(target));
]=] [=[
        /* update hash */
        if ((struct lyd_node *)term != target) {
            lyd_hash((struct lyd_node *)term);
        }
        lyd_hash(target);

        /* reinsert hash */
        LY_CHECK_RET(lyd_insert_hash(target));
]=])
replace_once([=[
    if (val_change) {
        term->flags |= LYD_NEW;
    }
]=] [=[
    if (val_change) {
        struct lyd_meta *cam_m, *cam_next;

        for (cam_m = term->meta; cam_m; cam_m = cam_next) {
            cam_next = cam_m->next;
            if (!strcmp(cam_m->annotation->module->name, "yang") && !strcmp(cam_m->name, "cam_json_raw")) {
                lyd_free_meta_single(cam_m);
            }
        }
        term->flags |= LYD_NEW;
        term->flags &= is_dflt ? ~0u : ~(LYD_WHEN_TRUE | CAM_CHECKED);
    }
]=])
replace_once([=[
            lyd_anydata_switch_value(new_any, node);
]=] [=[
            lyd_anydata_switch_value(new_any, node);
            cam_mark_new(node);
]=])
# A validation that fails updates the defaults of the modules that it was for.
replace_once([=[
LIBYANG_API_DEF LY_ERR
lyd_new_implicit_all(struct lyd_node **tree, const struct ly_ctx *ctx, uint32_t implicit_options, struct lyd_node **diff)
{
]=] [=[
LIBYANG_API_DEF LY_ERR
lyd_new_implicit_all(struct lyd_node **tree, const struct ly_ctx *ctx, uint32_t implicit_options, struct lyd_node **diff)
{
    return cam_new_implicit(tree, NULL, ctx, implicit_options, diff);
}

LY_ERR
cam_new_implicit(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx,
        uint32_t implicit_options, struct lyd_node **diff)
{
]=])
replace_once([=[
    /* add nodes for each module one-by-one */
    while ((mod = ly_ctx_get_module_iter(ctx, &i))) {
]=] [=[
    if (*tree) {
        cam_strip_any_defaults(*tree, module);
    }

    /* add nodes for each module one-by-one */
    while ((mod = ly_ctx_get_module_iter(ctx, &i))) {
]=])
replace_once([=[
        if (!mod->implemented) {
            continue;
        }

        /* the hash table is for the top-level nodes of one module */
]=] [=[
        for (root = *tree; root && (lyd_owner_module(root) != mod); root = root->next) {}
        if (!mod->implemented || (module && (mod != module)) || (!root && (implicit_options & CAM_IMPLICIT_PRESENT))) {
            continue;
        }

        /* the hash table is for the top-level nodes of one module */
]=])
replace_once([=[
    LY_LIST_FOR(*tree, root) {
        LYD_TREE_DFS_BEGIN(root, node) {
            if (node->schema && (node->schema->nodetype & LYD_NODE_INNER)) {
                if (!(node->flags & LYD_DEFAULT) && lysc_has_when(node->schema) && (LYD_CTX(node) == ctx)) {
]=] [=[
    LY_LIST_FOR(*tree, root) {
        if (module && (lyd_owner_module(root) != module)) {
            continue;
        }
        LYD_TREE_DFS_BEGIN(root, node) {
            if (node->schema && (node->schema->nodetype & LYD_NODE_INNER)) {
                if (!(node->flags & LYD_DEFAULT) && lysc_has_when(node->schema) && (LYD_CTX(node) == ctx)) {
]=])
# Preserve explicit RPC/action input vs output side on opaque nodes created by lyd_new_path.
replace_once([=[
                LY_CHECK_GOTO(ret = lyd_create_opaq(ctx, schema->name, strlen(schema->name), NULL, 0,
                        schema->module->name, strlen(schema->module->name), NULL, 0, NULL, LY_VALUE_JSON, NULL,
                        LYD_NODEHINT_LIST, &node), cleanup);
]=] [=[
                LY_CHECK_GOTO(ret = lyd_create_opaq(ctx, schema->name, strlen(schema->name), NULL, 0,
                        schema->module->name, strlen(schema->module->name), NULL, 0, NULL, LY_VALUE_JSON, NULL,
                        LYD_NODEHINT_LIST | ((schema->flags & LYS_IS_INPUT) ? 0x00010000u :
                        ((schema->flags & LYS_IS_OUTPUT) ? 0x00020000u : 0)), &node), cleanup);
]=])
replace_once([=[
                    LY_CHECK_GOTO(ret = lyd_create_opaq(ctx, schema->name, strlen(schema->name), NULL, 0,
                            schema->module->name, strlen(schema->module->name), value, value_size, NULL, format, NULL,
                            hints, &node), cleanup);
]=] [=[
                    hints |= (schema->flags & LYS_IS_INPUT) ? 0x00010000u :
                            ((schema->flags & LYS_IS_OUTPUT) ? 0x00020000u : 0);
                    LY_CHECK_GOTO(ret = lyd_create_opaq(ctx, schema->name, strlen(schema->name), NULL, 0,
                            schema->module->name, strlen(schema->module->name), value, value_size, NULL, format, NULL,
                            hints, &node), cleanup);
]=])
replace_once([=[
                    ret = lyd_create_opaq(ctx, schema->name, strlen(schema->name), NULL, 0, schema->module->name,
                            strlen(schema->module->name), value, value_size, NULL, format, NULL, hints, &node);
]=] [=[
                    hints |= (schema->flags & LYS_IS_INPUT) ? 0x00010000u :
                            ((schema->flags & LYS_IS_OUTPUT) ? 0x00020000u : 0);
                    ret = lyd_create_opaq(ctx, schema->name, strlen(schema->name), NULL, 0, schema->module->name,
                            strlen(schema->module->name), value, value_size, NULL, format, NULL, hints, &node);
]=])
file(WRITE "${new}" "${source}")

# An instance-identifier does not refer to a hidden node. The condition of a list
# has the same result for all entries, so none of them is left to be found.
set(path "${directory}/path.c")
file(SHA256 "${path}" digest)
if(NOT digest STREQUAL "ae5557e5b6f8bcf18baea2c1625c5630c1cb5167161a7a8008db5dcf3149ded0")
    message(FATAL_ERROR "Review the libyang data path workaround for this version")
endif()
file(READ "${path}" source)
# The text of a key is needed to find out which value it is.
replace_once("#include \"plugins_types.h\"\n" "#include \"plugins_internal.h\"\n#include \"plugins_types.h\"\n")
replace_once([=[
/**
 * @brief Parse NameTest and get the corresponding schema node.
]=] [=[
static const struct lysc_type *
cam_final_type(const struct lyd_value *value)
{
    /* a member can refer to a leaf that has a union type as well */
    while (value->realtype->basetype == LY_TYPE_UNION) {
        value = &value->subvalue->value;
    }
    return value->realtype;
}

/* Get the text that a value was read from. Only the names of modules are converted. */
static LY_ERR
cam_written_text(const struct ly_ctx *ctx, const struct lyd_value *value, const char **text)
{
    if (cam_type_names_modules(cam_final_type(value))) {
        return lydict_insert(ctx, lyd_value_get_canonical(ctx, value), 0, text);
    }
    return lydict_insert(ctx, value->subvalue->original, LYPLG_BITS2BYTES(value->subvalue->orig_size_bits), text);
}

static void
cam_free_typed(const struct ly_ctx *ctx, struct lyd_value *typed)
{
    if (typed) {
        LYSC_GET_TYPE_PLG(typed->realtype->plugin_ref)->free(ctx, typed);
        free(typed);
    }
}

/* Store a value like that of a leaf. */
static LY_ERR
cam_store_text(const struct lysc_node *schema, const char *text, uint32_t len, LY_VALUE_FORMAT format, void *prefix_data,
        struct lyd_value *value)
{
    const struct lysc_type *type = ((const struct lysc_node_leaf *)schema)->type;
    struct ly_err_item *err = NULL;
    LY_ERR rc;

    rc = LYSC_GET_TYPE_PLG(type->plugin_ref)->store(schema->module->ctx, type, len ? text : "", len * 8, 0, format,
            prefix_data, LYD_HINT_DATA, schema, value, NULL, &err);
    ly_err_free(err);
    return (rc == LY_EINCOMPLETE) ? LY_SUCCESS : rc;
}

/* Whether a path has a key that needs its type. */
ly_bool
cam_path_typed(const struct ly_path *path)
{
    LY_ARRAY_COUNT_TYPE u, v;

    LY_ARRAY_FOR(path, u) {
        LY_ARRAY_FOR(path[u].predicates, v) {
            LY_CHECK_RET(path[u].predicates[v].typed ? 1 : 0, 1);
        }
    }
    return 0;
}

/* Store the text of a key in a path. The canonical text is enough, unless the key is a
 * union that can give it another type than the text, or a path with such a key. Keep the
 * text and its prefixes, too, then. */
LY_ERR
cam_compile_key(const struct lysc_node *schema, const char *text, uint32_t len, LY_VALUE_FORMAT format, void *prefix_data,
        ly_bool log, struct ly_path_predicate *key)
{
    const struct ly_ctx *ctx = schema->module->ctx;
    const struct lysc_type *type = ((const struct lysc_node_leaf *)schema)->type;
    struct lyd_value *typed, canonical;
    const char *value = NULL;
    ly_bool same;
    LY_ERR r, rc;

    rc = lyd_value_validate3(schema, text, len, format, prefix_data, LYD_HINT_DATA, NULL, log, NULL, &value);
    LY_CHECK_RET(rc && (rc != LY_EINCOMPLETE), rc);
    key->value = value;

    typed = calloc(1, sizeof *typed);
    LY_CHECK_ERR_GOTO(!typed, r = LY_EMEM, error);
    r = cam_store_text(schema, text, len, format, prefix_data, typed);
    LY_CHECK_ERR_GOTO(r, free(typed), error);
    same = (typed->realtype->basetype == LY_TYPE_INST) ? !cam_path_typed(typed->target) :
            (typed->realtype->basetype != LY_TYPE_UNION);
    if (!same && (typed->realtype->basetype == LY_TYPE_UNION) && cam_keeps_type(type, typed) &&
            !cam_store_text(schema, value, strlen(value), LY_VALUE_JSON, NULL, &canonical)) {
        same = cam_keeps_type(type, &canonical) &&
                (canonical.subvalue->value.realtype == typed->subvalue->value.realtype) &&
                (cam_final_type(&canonical) == cam_final_type(typed));
        LYSC_GET_TYPE_PLG(canonical.realtype->plugin_ref)->free(ctx, &canonical);
    }
    if (same) {
        cam_free_typed(ctx, typed);
        return rc;
    }
    r = cam_written_text(ctx, typed, &value);
    LY_CHECK_ERR_GOTO(r, cam_free_typed(ctx, typed), error);
    lydict_remove(ctx, key->value);
    key->value = value;
    key->typed = typed;
    return rc;

error:
    lydict_remove(ctx, key->value);
    key->value = NULL;
    return r;
}

/* Create a key or an entry of a leaf-list with the text and the prefixes of a path. */
LY_ERR
cam_create_key(const struct lysc_node *schema, const struct ly_path_predicate *key, ly_bool store_only,
        struct lyd_node **node)
{
    const struct lyd_value_union *value = key->typed->subvalue;

    if (key->typed->realtype->basetype != LY_TYPE_UNION) {
        return lyd_create_term(schema, NULL, key->value, strlen(key->value) * 8, 1, store_only, NULL, LY_VALUE_JSON, NULL,
                LYD_HINT_DATA, NULL, node);
    }
    return lyd_create_term(schema, NULL, value->original, value->orig_size_bits, 1, store_only, NULL, value->format,
            value->prefix_data, value->hints, NULL, node);
}

/* Whether JSON data shows the type of a value, because it is not a string there. */
static ly_bool
cam_json_has_type(const struct lysc_type *type)
{
    switch (type->basetype) {
    case LY_TYPE_BOOL:
    case LY_TYPE_EMPTY:
    case LY_TYPE_INT8:
    case LY_TYPE_INT16:
    case LY_TYPE_INT32:
    case LY_TYPE_UINT8:
    case LY_TYPE_UINT16:
    case LY_TYPE_UINT32:
        return 1;
    default:
        return 0;
    }
}

/* Print the text of a key in a path. Reading it has to find the same entry. XML data has
 * the canonical text of the key, whatever this means. JSON data can show its type. */
LY_ERR
cam_print_key(const struct lysc_node *schema, const struct ly_path_predicate *key, LY_VALUE_FORMAT format,
        void *prefix_data, const char **text)
{
    const struct ly_ctx *ctx = schema->module->ctx;
    const char *str;
    ly_bool dynamic = 0;

    if (!key->typed) {
        return lyplg_type_print_val(schema, key->value, format, prefix_data, text);
    } else if ((format == LY_VALUE_CANON) || (format == LY_VALUE_LYB) ||
            ((format == LY_VALUE_JSON) && cam_json_has_type(cam_final_type(key->typed)))) {
        return lydict_dup(ctx, key->value, text);
    }
    str = LYSC_GET_TYPE_PLG(key->typed->realtype->plugin_ref)->print(ctx, key->typed, format, prefix_data, &dynamic, NULL);
    LY_CHECK_RET(!str, LY_EMEM);
    return dynamic ? lydict_insert_zc(ctx, (char *)str, text) : lydict_insert(ctx, str, 0, text);
}

/* Get one text for all paths that lead to an entry. It is the canonical text of the key,
 * unless this means another value there. */
static LY_ERR
cam_entry_text(const struct lyd_value *typed, const struct lyd_node *key, const struct lyd_node *tree, const char **text)
{
    const struct ly_ctx *ctx = LYD_CTX(key);
    const struct lyplg_type *plugin = LYSC_GET_TYPE_PLG(typed->realtype->plugin_ref);
    const char *canonical = lyd_value_get_canonical(ctx, typed);
    const struct lyd_value *entry = &((const struct lyd_node_term *)key)->value;
    struct lyd_value value, read;
    ly_bool same = 0;
    LY_ERR rc = LY_SUCCESS;

    LY_CHECK_RET(!canonical, LY_EMEM);
    if (!cam_store_text(key->schema, canonical, strlen(canonical), LY_VALUE_JSON, NULL, &value)) {
        rc = cam_read_at(&value, key, tree, &read, &same);
        plugin->free(ctx, &value);
        LY_CHECK_RET(rc);
        if (same) {
            same = !plugin->compare(ctx, &read, typed);
            plugin->free(ctx, &read);
        }
    }
    if (same) {
        return lydict_insert(ctx, canonical, 0, text);
    }
    /* an entry from LYB data has no text */
    same = (entry->realtype->basetype == LY_TYPE_UNION) && (entry->subvalue->format != LY_VALUE_LYB);
    return cam_written_text(ctx, same ? entry : typed, text);
}

/* Give the keys in a path the types that they have in the node that it leads to. The
 * path is @p changed if one of them gets another text. */
LY_ERR
cam_adopt_keys(struct ly_path *path, const struct lyd_node *node, const struct lyd_node *tree, ly_bool *changed)
{
    struct ly_path_predicate *pred;
    const struct lysc_node *schema;
    struct lyd_node *key;
    struct lyd_value read;
    const char *text;
    LY_ARRAY_COUNT_TYPE u, v;
    ly_bool same;

    *changed = 0;
    for (u = LY_ARRAY_COUNT(path); u && node; --u, node = node->parent) {
        LY_ARRAY_FOR(path[u - 1].predicates, v) {
            pred = &path[u - 1].predicates[v];
            if (!pred->typed) {
                continue;
            }
            schema = (pred->type == LY_PATH_PREDTYPE_LIST) ? pred->key : NULL;
            key = (struct lyd_node *)node;
            if (schema && lyd_find_sibling_schema(lyd_child(node), schema, &key)) {
                continue;
            }
            LY_CHECK_RET(cam_read_at(pred->typed, key, tree, &read, &same));
            if (!same) {
                continue;
            }
            LYSC_GET_TYPE_PLG(pred->typed->realtype->plugin_ref)->free(LYD_CTX(node), pred->typed);
            *pred->typed = read;
            LY_CHECK_RET(cam_entry_text(pred->typed, key, tree, &text));
            *changed |= (text != pred->value);
            lydict_remove(LYD_CTX(node), pred->value);
            pred->value = text;
        }
    }
    return LY_SUCCESS;
}

/**
 * @brief Parse NameTest and get the corresponding schema node.
]=])
replace_once("                r = lyd_value_validate3(key, val, val_len, format, prefix_data, LYD_HINT_DATA, NULL, 1, NULL, &p->value);"
             "                r = cam_compile_key(key, val, val_len, format, prefix_data, 1, p);")
replace_once("        r = lyd_value_validate3(ctx_node, val, val_len, format, prefix_data, LYD_HINT_DATA, NULL, 1, NULL, &p->value);"
             "        r = cam_compile_key(ctx_node, val, val_len, format, prefix_data, 1, p);")
replace_once([=[
            (*dup)[u].key = pred[u].key;
            lydict_dup(ctx, pred[u].value, &(*dup)[u].value);
            break;
]=] [=[
            (*dup)[u].key = pred[u].key;
            lydict_dup(ctx, pred[u].value, &(*dup)[u].value);
            if (pred[u].typed) {
                (*dup)[u].typed = malloc(sizeof *(*dup)[u].typed);
                LY_CHECK_RET(!(*dup)[u].typed, LY_EMEM);
                rc = LYSC_GET_TYPE_PLG(pred[u].typed->realtype->plugin_ref)->duplicate(ctx, pred[u].typed, (*dup)[u].typed);
                LY_CHECK_ERR_RET(rc, free((*dup)[u].typed); (*dup)[u].typed = NULL, rc);
            }
            break;
]=])
replace_once([=[
ly_path_dup_predicates(const struct ly_ctx *ctx, const struct ly_path_predicate *pred, struct ly_path_predicate **dup)
{
    LY_ARRAY_COUNT_TYPE u;
]=] [=[
ly_path_dup_predicates(const struct ly_ctx *ctx, const struct ly_path_predicate *pred, struct ly_path_predicate **dup)
{
    LY_ARRAY_COUNT_TYPE u;
    LY_ERR rc;
]=])
replace_once([=[
            lydict_remove(ctx, predicates[u].value);
]=] [=[
            lydict_remove(ctx, predicates[u].value);
            cam_free_typed(ctx, predicates[u].typed);
]=])
replace_once([=[
                LY_CHECK_RET(lyd_create_term(path[u].node, prev_node, path[u].predicates[0].value,
                        strlen(path[u].predicates[0].value) * 8, 1, 1, NULL, LY_VALUE_CANON, NULL, LYD_HINT_DATA,
                        NULL, &target));
                lyd_find_sibling_first(ctx_node, target, &node);
                lyd_free_tree(target);
]=] [=[
                if (path[u].predicates[0].typed) {
                    LY_CHECK_RET(cam_create_key(path[u].node, &path[u].predicates[0], 1, &target));
                } else {
                    LY_CHECK_RET(lyd_create_term(path[u].node, prev_node, path[u].predicates[0].value,
                            strlen(path[u].predicates[0].value) * 8, 1, 1, NULL, LY_VALUE_CANON, NULL, LYD_HINT_DATA,
                            NULL, &target));
                }
                rc = cam_find_sibling(ctx_node, target, &node);
                lyd_free_tree(target);
                LY_CHECK_RET(rc == LY_EMEM, rc);
]=])
replace_once([=[
                LY_CHECK_RET(lyd_create_list(path[u].node, path[u].predicates, vars, 1, &target));
                lyd_find_sibling_first(ctx_node, target, &node);
                lyd_free_tree(target);
                break;
            }
        } else {
]=] [=[
                LY_CHECK_RET(lyd_create_list(path[u].node, path[u].predicates, vars, 1, &target));
                rc = cam_find_sibling(ctx_node, target, &node);
                lyd_free_tree(target);
                LY_CHECK_RET(rc == LY_EMEM, rc);
                break;
            }
        } else {
]=])
replace_once([=[
            if (lyd_find_sibling_val(ctx_node, path[u].node, NULL, 0, &node) && with_opaq) {
                if (!lyd_find_sibling_opaq_next(ctx_node, path[u].node->name, &node) &&
                        (lyd_node_module(node) != path[u].node->module)) {
                    /* non-matching opaque node */
                    node = NULL;
                }
            }
]=] [=[
            if (lyd_find_sibling_val(ctx_node, path[u].node, NULL, 0, &node) && with_opaq) {
                node = NULL;
                LY_LIST_FOR((struct lyd_node *)ctx_node, elem) {
                    if (!elem->schema && cam_opaq_matches_schema(elem, path[u].node)) {
                        if ((path[u].node->nodetype & (LYS_LIST | LYS_LEAFLIST)) && cam_is_empty_json_array_opaq(elem)) {
                            continue;
                        }
                        node = elem;
                        break;
                    }
                }
            }
]=])
replace_once([=[
    struct lyd_node *prev_node = NULL, *elem, *node = NULL, *target;
    uint64_t pos;

    assert(path && (ctx_node || tree));
]=] [=[
    struct lyd_node *prev_node = NULL, *elem, *node = NULL, *target;
    uint64_t pos;
    LY_ERR rc;

    assert(path && (ctx_node || tree));
]=])
replace_once([=[
        if (!node) {
            /* no matching nodes */
            break;
        }
]=] [=[
        if (node && (node->flags & CAM_HIDDEN)) {
            node = NULL;
        }
        if (!node) {
            /* no matching nodes */
            break;
        }
]=])
replace_once([=[
    while ((node = lys_getnext(node, sparent, mod->compiled, getnext_opts))) {
        if (node->module != mod) {
            continue;
        }

        if (!ly_strncmp(node->name, name, name_len)) {
            break;
        }
    }
]=] [=[
    node = cam_find_schema(sparent, mod, name, name_len, getnext_opts);
]=])
file(WRITE "${path}" "${source}")

set(paths "${directory}/path.h")
file(SHA256 "${paths}" digest)
if(NOT digest STREQUAL "10fee41dbda59e01d0572724487e7692a91dc21d18c217889e49ab9d797efdea")
    message(FATAL_ERROR "Review the libyang data path workaround for this version")
endif()
file(READ "${paths}" source)
replace_once([=[
                char *variable;             /**< XPath variable used instead of the value */
            };
        };
    };
};
]=] [=[
                char *variable;             /**< XPath variable used instead of the value */
            };
        };
    };
    struct lyd_value *typed;                /**< the key with the text and prefixes of the path, if the
                                                 canonical text can have another type */
};
]=])
file(WRITE "${paths}" "${source}")

# A path is printed with the names that its keys have in the data.
foreach(plugin instanceid:ce4d0fae44a1522521230a9c25cc0fcf9297fe16322657a854e1ae2996a138b9
        node_instanceid:1879f73918864523be8f2ccbe836292f7e3d75a9ebc2f1c9588dc581a0f61595)
    string(REPLACE ":" ";" plugin "${plugin}")
    list(GET plugin 0 name)
    list(GET plugin 1 expected)
    set(instance "${directory}/plugins_types/${name}.c")
    file(SHA256 "${instance}" digest)
    if(NOT digest STREQUAL expected)
        message(FATAL_ERROR "Review the libyang ${name} workaround for this version")
    endif()
    file(READ "${instance}" source)
    replace_once("lyplg_type_print_val(pred->key, pred->value, format" "cam_print_key(pred->key, pred, format")
    replace_once("lyplg_type_print_val(path[u].node, pred->value, format" "cam_print_key(path[u].node, pred, format")
    if(name STREQUAL "instanceid")
        replace_once("#include \"path.h\"\n" "#include \"path.h\"\n#include \"xpath.h\"\n")
        replace_once([=[
        const struct lyd_node *ctx_node, const struct lyd_node *UNUSED(tree), struct lyd_value *storage,
        struct ly_err_item **err)
{
    LY_ERR ret = LY_SUCCESS;
    struct lysc_type_instanceid *type_inst = (struct lysc_type_instanceid *)storage->realtype;
    const char *value;
    char *path;
]=] [=[
        const struct lyd_node *ctx_node, const struct lyd_node *tree, struct lyd_value *storage,
        struct ly_err_item **err)
{
    LY_ERR ret = LY_SUCCESS;
    struct lysc_type_instanceid *type_inst = (struct lysc_type_instanceid *)storage->realtype;
    struct lyd_node *target;
    const char *value;
    char *path;
    ly_bool changed;
]=])
        replace_once("instanceid_path2str(path, LY_VALUE_JSON, NULL, &canon)" "instanceid_path2str(path, LY_VALUE_CANON, NULL, &canon)")
        replace_once("(format == LY_VALUE_CANON) || (format == LY_VALUE_JSON) || (format == LY_VALUE_LYB)"
                     "(format == LY_VALUE_CANON) || (format == LY_VALUE_LYB) ||
            ((format == LY_VALUE_JSON) && !cam_path_typed(value->target))")
        # The names in a path do not depend on the module of the leaf in JSON.
        replace_once("instanceid_path2str(value->target, format, prefix_data, &ret)"
                     "instanceid_path2str(value->target, format, (format == LY_VALUE_JSON) ? NULL : prefix_data, &ret)")
        replace_once("ly_path_eval(storage->target, ctx_node, NULL, NULL)" "ly_path_eval(storage->target, ctx_node, NULL, &target)")
        replace_once([=[
        return ly_err_new(err, ret, LYVE_DATA, path, strdup("instance-required"), LY_ERRMSG_NOINST, value);
    }

    return LY_SUCCESS;
]=] [=[
        return ly_err_new(err, ret, LYVE_DATA, path, strdup("instance-required"), LY_ERRMSG_NOINST, value);
    }

    ret = cam_adopt_keys(storage->target, target, tree, &changed);
    if (!ret && changed) {
        LY_CHECK_RET(instanceid_path2str(storage->target, LY_VALUE_CANON, NULL, &path));
        lydict_remove(ctx, storage->_canonical);
        storage->_canonical = NULL;
        ret = lydict_insert_zc(ctx, path, &storage->_canonical);
    }
    return ret;
]=])
    endif()
    file(WRITE "${instance}" "${source}")
endforeach()

# The check of the schema has to see the same nodes, or it warns about them.
set(compile "${directory}/schema_compile.c")
file(SHA256 "${compile}" digest)
if(NOT digest STREQUAL "ed85de36bae3e47999ed187d5d81462f77e784b7a49656b24b7971c4bc8875f2")
    message(FATAL_ERROR "Review the libyang condition check workaround for this version")
endif()
file(READ "${compile}" source)
replace_once([=[
                        when->context, when->context, &tmp_set, LYXP_SCNODE_SCHEMA);
]=] [=[
                        when->context, when->context, &tmp_set, LYXP_SCNODE_SCHEMA |
                        ((node->flags & LYS_CONFIG_R) ? LYXP_ACCESS_TREE_ALL : 0));
]=])
replace_once([=[
    opts = LYXP_SCNODE_SCHEMA | ((node->flags & LYS_IS_OUTPUT) ? LYXP_SCNODE_OUTPUT : 0);

    /* check "when" */
]=] [=[
    opts = LYXP_SCNODE_SCHEMA | ((node->flags & LYS_IS_OUTPUT) ? LYXP_SCNODE_OUTPUT : 0) |
            ((node->flags & LYS_CONFIG_R) ? LYXP_ACCESS_TREE_ALL : 0);

    /* check "when" */
]=])
file(WRITE "${compile}" "${source}")

# A leafref has the values of its target (RFC 7950 section 9.9), also of a union.
# There a value can get another type than the first one that accepts it, so look for
# each text that it can have. A leafref followed by "deref" has access to the same
# nodes as the rest of the expression.
set(plugins "${directory}/plugins_types.c")
file(SHA256 "${plugins}" digest)
if(NOT digest STREQUAL "7e0c6bea996c9e5f1533b4f49496a134828ba1e34f5c5596a895ef01678a3708")
    message(FATAL_ERROR "Review the libyang leafref resolution workaround for this version")
endif()
file(READ "${plugins}" source)
replace_range([=[
LIBYANG_API_DEF LY_ERR
lyplg_type_resolve_leafref(const struct lysc_type_leafref *lref,]=]
              [=[
LIBYANG_API_DEF uint64_t
lyplg_type_get_highest_set_bit_pos(]=] [=[
static LY_ERR
cam_add_text(const struct ly_ctx *ctx, const struct lyd_value *value, struct ly_set *texts)
{
    const char *text = lyd_value_get_canonical(ctx, value);
    LY_ERR rc;

    LY_CHECK_RET(!text, LY_EMEM);
    LY_CHECK_RET(lydict_insert(ctx, text, 0, &text));
    rc = ly_set_contains(texts, (void *)text, NULL) ? LY_EEXIST : ly_set_add(texts, text, 1, NULL);
    if (rc) {
        lydict_remove(ctx, text);
    }
    return (rc == LY_EEXIST) ? LY_SUCCESS : rc;
}

/* Add the texts that a value has as each of the types of its union, or as a path to an
 * entry in the @p tree. They are in the dictionary. */
LY_ERR
cam_add_readings(const struct ly_ctx *ctx, const struct lyd_value *value, const struct lyd_node *tree, struct ly_set *texts)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)value->realtype;
    const struct lyplg_type *plugin = LYSC_GET_TYPE_PLG(value->realtype->plugin_ref);
    struct lyd_value member;
    struct ly_err_item *err = NULL;
    uint32_t i, round, *prev_lo, temp_lo = 0;
    LY_ERR rc;

    if ((type_u->basetype == LY_TYPE_INST) && tree && cam_path_typed(value->target)) {
        LY_CHECK_RET(plugin->duplicate(ctx, value, &member));
        prev_lo = ly_temp_log_options(&temp_lo);
        rc = plugin->validate_tree(ctx, member.realtype, tree, tree, &member, &err);
        ly_temp_log_options(prev_lo);
        ly_err_free(err);
        rc = rc ? rc : cam_add_text(ctx, &member, texts);
        plugin->free(ctx, &member);
        LY_CHECK_RET(rc == LY_EMEM, rc);
    }
    if (type_u->basetype != LY_TYPE_UNION) {
        return cam_add_text(ctx, value, texts);
    }

    for (round = 0; round <= LY_ARRAY_COUNT(type_u->types); ++round) {
        if (!cam_union_try(type_u, value->subvalue, round, &i)) {
            continue;
        }
        rc = cam_union_member(ctx, type_u, i, value->subvalue, &member);
        LY_CHECK_RET(rc == LY_EMEM, rc);
        if (!rc) {
            rc = cam_add_readings(ctx, &member, tree, texts);
            LYSC_GET_TYPE_PLG(member.realtype->plugin_ref)->free(ctx, &member);
            LY_CHECK_RET(rc);
        }
    }
    return LY_SUCCESS;
}

/* Get what the value of a union would be in the leaf @p target, if that is @p valid. */
LY_ERR
cam_settle_at(const struct lyd_value *value, const struct lyd_node *target, const struct lyd_node *tree,
        struct lyd_value *settled, ly_bool *valid)
{
    const struct ly_ctx *ctx = LYD_CTX(target);
    const struct lysc_type *type = ((const struct lysc_node_leaf *)target->schema)->type;
    struct ly_err_item *err = NULL;
    uint32_t *prev_lo, temp_lo = 0;
    LY_ERR rc;

    *valid = 0;
    LY_CHECK_RET(LYSC_GET_TYPE_PLG(value->realtype->plugin_ref)->duplicate(ctx, value, settled));
    if (value->realtype == ((const struct lyd_node_term *)target)->value.realtype) {
        prev_lo = ly_temp_log_options(&temp_lo);
        rc = LYSC_GET_TYPE_PLG(type->plugin_ref)->validate_tree ?
                LYSC_GET_TYPE_PLG(type->plugin_ref)->validate_tree(ctx, type, target, tree, settled, &err) : LY_SUCCESS;
        ly_temp_log_options(prev_lo);
        ly_err_free(err);
        if (rc) {
            LYSC_GET_TYPE_PLG(settled->realtype->plugin_ref)->free(ctx, settled);
            return (rc == LY_EMEM) ? rc : LY_SUCCESS;
        }
    }
    *valid = 1;
    return LY_SUCCESS;
}

/* Get what the value of a union would be in the leaf @p target, if that is the @p same
 * value as the one there. A chain of leafrefs ends, also through unions. */
LY_ERR
cam_read_at(const struct lyd_value *value, const struct lyd_node *target, const struct lyd_node *tree,
        struct lyd_value *read, ly_bool *same)
{
    const struct ly_ctx *ctx = LYD_CTX(target);

    LY_CHECK_RET(cam_settle_at(value, target, tree, read, same));
    if (*same) {
        *same = !strcmp(lyd_value_get_canonical(ctx, read),
                lyd_value_get_canonical(ctx, &((const struct lyd_node_term *)target)->value));
        if (!*same) {
            LYSC_GET_TYPE_PLG(read->realtype->plugin_ref)->free(ctx, read);
        }
    }
    return LY_SUCCESS;
}

LIBYANG_API_DEF LY_ERR
lyplg_type_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg)
{
    return cam_resolve_leafref(lref, node, value, tree, targets, errmsg, NULL, LYXP_IGNORE_WHEN, 0);
}

/* Find the targets with the value of a leafref. A value in a union has the type that
 * it would have in the target. If @p adopt is set, it gets this type. */
LY_ERR
cam_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg, const struct lyxp_set *caller,
        uint32_t options, ly_bool adopt)
{
    LY_ERR rc = LY_SUCCESS, r;
    const struct ly_ctx *ctx;
    struct lyxp_expr *path = NULL;
    const struct ly_err_item *e;
    struct lyxp_set set = {0};
    struct ly_set texts = {0};
    struct lyd_value read;
    struct lyd_node *target;
    const char *text;
    uint32_t i, t;
    int len;
    ly_bool same, found = 0;

    LY_CHECK_ARG_RET(NULL, lref, node, value, errmsg, LY_EINVAL);
    ctx = LYD_CTX(node);
    *errmsg = NULL;
    if (targets) {
        *targets = NULL;
    }

    if (cam_can_change(value->realtype)) {
        LY_CHECK_GOTO(rc = cam_add_readings(ctx, value, tree, &texts), cleanup);
    }
    for (t = 0; !t || (t < texts.count); ++t) {
        text = texts.count ? texts.objs[t] : lyd_value_get_canonical(ctx, value);
        lyxp_expr_free(path);
        path = NULL;
        lyxp_set_free_content(&set);
        memset(&set, 0, sizeof set);

        if (!strchr(text, '\"') || !strchr(text, '\'')) {
            /* get the path with the value */
            r = lyplg_type_resolve_leafref_get_target_path(lref->path, node->schema, LY_VALUE_SCHEMA_RESOLVED,
                    lref->prefixes, text, &path);
            LY_CHECK_GOTO(r == LY_ENOT, cleanup);
            LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        } /* else value with both ' and ", XPath does not support that */

        /* The value has the names of modules, not the prefixes of the schema, so do not convert it. */
        rc = cam_xpath_eval(ctx, path ? path : lref->path, node->schema->module, LY_VALUE_SCHEMA_RESOLVED, lref->prefixes,
                node, node, tree, NULL, &set, options | CAM_NODE_TEXT, NULL, caller);
        if (rc) {
            e = ly_err_last(ctx);
            if (e && (e->err == rc) && e->msg) {
                len = asprintf(errmsg, "Invalid leafref value \"%s\" - XPath evaluation error (%s).", text, e->msg);
            } else {
                len = asprintf(errmsg, "Invalid leafref value \"%s\" - XPath evaluation error.", text);
            }
            LY_CHECK_ERR_GOTO(len == -1, *errmsg = NULL; rc = LY_EMEM, cleanup);
            goto cleanup;
        }

        for (i = 0; i < set.used; ++i) {
            if (set.val.nodes[i].type != LYXP_NODE_ELEM) {
                continue;
            }
            target = set.val.nodes[i].node;
            if (strcmp(lyd_get_value(target), text)) {
                continue;
            }
            if (texts.count && target->schema) {
                LY_CHECK_GOTO(rc = cam_read_at(value, target, tree, &read, &same), cleanup);
                if (!same) {
                    continue;
                }
                if (adopt && !found) {
                    LYSC_GET_TYPE_PLG(value->realtype->plugin_ref)->free(ctx, value);
                    *value = read;
                } else {
                    LYSC_GET_TYPE_PLG(read.realtype->plugin_ref)->free(ctx, &read);
                }
            }
            found = 1;
            if (!targets) {
                goto cleanup;
            } else if (!*targets) {
                LY_CHECK_GOTO(rc = ly_set_new(targets), cleanup);
            }
            LY_CHECK_GOTO(rc = ly_set_add(*targets, target, 0, NULL), cleanup);
        }
    }

    if (!found) {
        rc = LY_ENOTFOUND;
        if (asprintf(errmsg, LY_ERRMSG_NOLREF_VAL, lyd_value_get_canonical(ctx, value), lref->path->expr) == -1) {
            *errmsg = NULL;
            rc = LY_EMEM;
        }
    }

cleanup:
    for (t = 0; t < texts.count; ++t) {
        lydict_remove(ctx, texts.objs[t]);
    }
    ly_set_erase(&texts, NULL);
    lyxp_expr_free(path);
    lyxp_set_free_content(&set);
    return rc;
}

]=])
# Quoted JSON int64/uint64 strings carry LYD_VALHINT_STRING | LYD_VALHINT_NUM64 (none of
# DECNUM|OCTNUM|HEXNUM); RFC 7951 section 6.1 / RFC 7950 section 9.2.1 require decimal base.
replace_once([=[
    switch (hints & (LYD_VALHINT_DECNUM | LYD_VALHINT_OCTNUM | LYD_VALHINT_HEXNUM)) {
    case LYD_VALHINT_DECNUM:
        return LY_BASE_DEC;
]=] [=[
    switch (hints & (LYD_VALHINT_DECNUM | LYD_VALHINT_OCTNUM | LYD_VALHINT_HEXNUM)) {
    case 0:
    case LYD_VALHINT_DECNUM:
        return LY_BASE_DEC;
]=])
file(WRITE "${plugins}" "${source}")

# The compiler resolves the target of a leafref only for schema nodes. An
# annotation keeps a type without a target, and storing a value crashed.
set(leafref "${directory}/plugins_types/leafref.c")
file(SHA256 "${leafref}" digest)
if(NOT digest STREQUAL "16418aac4544f81dbc9ac129c1c348956b91f83b429d6a0c4afba6826265ddd5")
    message(FATAL_ERROR "Review the libyang leafref annotation workaround for this version")
endif()
file(READ "${leafref}" source)
replace_once([=[
    assert(type_lr->realtype);
]=] [=[
    if (!type_lr->realtype) {
        if (options & LYPLG_TYPE_STORE_DYNAMIC) {
            free((void *)value);
        }
        return ly_err_new(err, LY_EVALID, LYVE_DATA, NULL, NULL, "An annotation with a leafref type is not supported.");
    }
]=])
replace_once([=[
#include "tree_data_internal.h" /* lyd_link_leafref_node */
]=] [=[
#include "tree_data_internal.h" /* lyd_link_leafref_node */
#include "xpath.h"
]=])
replace_once([=[
    rc = lyplg_type_resolve_leafref(type_lr, ctx_node, storage, tree,
            (ly_ctx_get_options(ctx) & LY_CTX_LEAFREF_LINKING) ? &targets : NULL, &errmsg);
]=] [=[
    link = type_lr->require_instance && (ly_ctx_get_options(ctx) & LY_CTX_LEAFREF_LINKING);
    rc = cam_resolve_leafref(type_lr, ctx_node, storage, tree, link ? &targets : NULL, &errmsg, NULL, LYXP_IGNORE_WHEN, 1);
    if (rc && !type_lr->require_instance) {
        /* without a target nothing decides about the type */
        free(errmsg);
        rc = (rc == LY_EMEM) ? rc : cam_union_reset(ctx, storage);
        goto cleanup;
    }
]=])
# The value of a target can have another type than the first one that accepts the text.
replace_once([=[
    if (!type_lr->require_instance) {
        /* redundant to resolve */
        return LY_SUCCESS;
    }

    link = ]=] [=[
    if (!type_lr->require_instance && !cam_can_change(type)) {
        /* redundant to resolve */
        return LY_SUCCESS;
    }

    link = ]=])
replace_once([=[
    char *errmsg = NULL, *path;
    struct ly_set *targets = NULL;
    uint32_t i;
]=] [=[
    char *errmsg = NULL, *path;
    struct ly_set *targets = NULL;
    uint32_t i;
    ly_bool link;
]=])
replace_once([=[
    if (ly_ctx_get_options(ctx) & LY_CTX_LEAFREF_LINKING) {
        for (i = 0; i < targets->count; ++i) {
]=] [=[
    if (link) {
        for (i = 0; i < targets->count; ++i) {
]=])
file(WRITE "${leafref}" "${source}")

# A union reports every failed leafref as a missing target.
set(union "${directory}/plugins_types/union.c")
file(SHA256 "${union}" digest)
if(NOT digest STREQUAL "f425777693f79db5fcfdc588150f5f209a8b32a480238e46cff36ae1605b9535")
    message(FATAL_ERROR "Review the libyang union annotation workaround for this version")
endif()
file(READ "${union}" source)
replace_once([=[
#include "plugins_internal.h" /* LY_TYPE_*_STR */
]=] [=[
#include "plugins_internal.h" /* LY_TYPE_*_STR */
#include "xpath.h"
]=])
# Some types, such as date-and-time, read the text up to a zero at its end.
replace_once("*original = calloc(1, LYPLG_BITS2BYTES(value_size_bits));"
             "*original = calloc(1, LYPLG_BITS2BYTES(value_size_bits) + 1);")
replace_once("dup_val->original = calloc(1, LYPLG_BITS2BYTES(orig_val->orig_size_bits));"
             "dup_val->original = calloc(1, LYPLG_BITS2BYTES(orig_val->orig_size_bits) + 1);")
replace_once("    if (!err || (type->basetype != LY_TYPE_LEAFREF)) {"
             "    if (!err || (type->basetype != LY_TYPE_LEAFREF) || !((const struct lysc_type_leafref *)type)->realtype) {")
replace_once([=[
/**
 * @brief Find the first valid type for a union value.
]=] [=[
/* The member that LYB data names, which has accepted the original text. */
static uint32_t
cam_union_first(const struct lyd_value_union *value)
{
    uint32_t index = 0;

    if (value->format == LY_VALUE_LYB) {
        lyb_parse_union(value->original, 0, &index, NULL, NULL);
    }
    return index;
}

/* Get the member that validation tries in the @p round, from 0 up to the number of
 * members. It starts with the one that LYB data names. The members before that one
 * have rejected the original text, but can accept it if other nodes exist now. */
ly_bool
cam_union_try(const struct lysc_type_union *type, const struct lyd_value_union *value, uint32_t round, uint32_t *index)
{
    uint32_t first = cam_union_first(value);

    *index = round ? round - 1 : first;
    return !round || (*index > first) || ((*index < first) && cam_needs_instance(type->types[*index]));
}

/* Store the value of a union as one of its members. */
LY_ERR
cam_union_member(const struct ly_ctx *ctx, const struct lysc_type_union *type, uint32_t index,
        const struct lyd_value_union *value, struct lyd_value *member)
{
    struct lyd_value_union copy = *value;
    struct ly_err_item *err = NULL;
    uint32_t *prev_lo, temp_lo = 0;
    LY_ERR rc;

    memset(&copy.value, 0, sizeof copy.value);
    prev_lo = ly_temp_log_options(&temp_lo);
    rc = union_store_type(ctx, (struct lysc_type_union *)type, index, &copy, 0, 0, NULL, NULL, NULL, &err);
    ly_temp_log_options(prev_lo);
    ly_err_free(err);
    *member = copy.value;
    return (rc == LY_EINCOMPLETE) ? LY_SUCCESS : rc;
}

/* Give the value of a union the first type that accepts its text. A path stays as it is. */
LY_ERR
cam_union_reset(const struct ly_ctx *ctx, struct lyd_value *value)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)value->realtype;
    struct lyd_value member;
    uint32_t i, round;
    LY_ERR rc;

    if (type_u->basetype != LY_TYPE_UNION) {
        return LY_SUCCESS;
    }
    for (round = 0; round <= LY_ARRAY_COUNT(type_u->types); ++round) {
        if (!cam_union_try(type_u, value->subvalue, round, &i)) {
            continue;
        }
        rc = cam_union_member(ctx, type_u, i, value->subvalue, &member);
        LY_CHECK_RET(rc == LY_EMEM, rc);
        if (!rc) {
            LYSC_GET_TYPE_PLG(value->subvalue->value.realtype->plugin_ref)->free(ctx, &value->subvalue->value);
            value->subvalue->value = member;
            lydict_remove(ctx, value->_canonical);
            value->_canonical = NULL;
            return lydict_insert(ctx, lyd_value_get_canonical(ctx, &value->subvalue->value), 0, &value->_canonical);
        }
    }
    return LY_SUCCESS;
}

/**
 * @brief Find the first valid type for a union value.
]=])
# Trying all members with the text of the stored value turned the string "01" from
# LYB data into a number.
replace_once("    for (u = 0; u < LY_ARRAY_COUNT(type_u->types); ++u) {
        ret = union_store_type("
             "    for (round = 0; round <= LY_ARRAY_COUNT(type_u->types); ++round) {
        if (!cam_union_try(type_u, subvalue, round, &index)) {
            continue;
        }
        u = index;
        ret = union_store_type(")
replace_once("    if (u == LY_ARRAY_COUNT(type_u->types)) {" "    if (round > LY_ARRAY_COUNT(type_u->types)) {")
replace_once([=[
    struct ly_err_item **errs = NULL, *e;
    uint32_t *prev_lo, temp_lo = 0;
]=] [=[
    struct ly_err_item **errs = NULL, *e;
    uint32_t *prev_lo, temp_lo = 0, round, index;
]=])
# The canonical text of a value can be another text for the types that follow.
replace_once([=[
                &subvalue->format, &subvalue->prefix_data);
        LY_CHECK_GOTO(ret, cleanup);

        /* use the first usable and valid subtype to store the value */
]=] [=[
                &subvalue->format, &subvalue->prefix_data);
        LY_CHECK_GOTO(ret, cleanup);
        subvalue->format = (subvalue->format == LY_VALUE_CANON) ? LY_VALUE_JSON : subvalue->format;

        /* use the first usable and valid subtype to store the value */
]=])
# LYB data names the type, and so does the hash of a list entry, which is made of the
# LYB form of its keys. The pinned engine stored the value again to get the number,
# which gave a validated value its first type back.
replace_once([=[
/**
 * @brief Create LYB data for printing.
]=] [=[
/* The number of the type that the value has. */
static uint32_t
cam_union_index(const struct lysc_type_union *type_u, const struct lyd_value_union *value)
{
    const struct lysc_type *type;
    uint32_t i = cam_union_first(value), first = i;

    do {
        type = type_u->types[i];
        if (type->basetype == LY_TYPE_LEAFREF) {
            type = ((const struct lysc_type_leafref *)type)->realtype;
        }
        if (type == value->value.realtype) {
            return i;
        }
        i = (i + 1) % LY_ARRAY_COUNT(type_u->types);
    } while (i != first);
    return first;
}

/**
 * @brief Create LYB data for printing.
]=])
replace_once([=[
    LY_ERR r;
    struct ly_err_item *err;
    uint64_t pval_size_bits;
    uint32_t num = 0, type_idx = 0;
    ly_bool dynamic;
    void *pval;
]=] [=[
    uint64_t pval_size_bits;
    uint32_t num = 0;
    ly_bool dynamic = 0;
    void *pval;
]=])
replace_range([=[
    /* learn the type index, must succeed because have been called before */
]=]
              [=[
    /* print subvalue in LYB format */
]=] "")
replace_once("lyb_union_print(const struct ly_ctx *ctx, struct" "lyb_union_print(const struct ly_ctx *UNUSED(ctx), struct")
replace_once("    num = htole32(type_idx);" "    num = htole32(cam_union_index(type_u, subvalue));")
replace_once("    if ((format == LY_VALUE_LYB) && (subvalue->format == LY_VALUE_LYB)) {
        /* The return value is already ready. */"
             "    if ((format == LY_VALUE_LYB) && (subvalue->format == LY_VALUE_LYB) &&
            (subvalue->value.realtype->basetype != LY_TYPE_UNION) &&
            (cam_union_index(type_u, subvalue) == cam_union_first(subvalue))) {
        /* The return value is already ready. */")
replace_once("    } else if ((format == LY_VALUE_LYB) && (subvalue->format != LY_VALUE_LYB)) {"
             "    } else if (format == LY_VALUE_LYB) {")
file(WRITE "${union}" "${source}")

# The parsers check nested nodes and queue conditions as they go, which loses
# conditions from LYB and can leave the queue pointing at replaced defaults.
# Parse only, then validate the finished tree like any other datastore.
# MultiError can record an invalid value before the validation pass even
# starts. Preserve that result if a later condition cannot be resolved.
set(parser "${directory}/tree_data.c")
file(SHA256 "${parser}" digest)
if(NOT digest STREQUAL "50faf280f5b59eeb128d4cecc897caf24d74f7894565503ad0174a9e33fe8c9b")
    message(FATAL_ERROR "Review the libyang parse diagnostics workaround for this version")
endif()
file(READ "${parser}" source)
replace_once("#include \"in_internal.h\"\n" "#include \"in_internal.h\"\n#include \"json.h\"\n")
foreach(call IN ITEMS "lyd_parse_xml(ctx, parent" "lyd_parse_json(ctx, parent, NULL" "lyd_parse_lyb(ctx, parent")
    replace_once("${call}, first_p, in, parse_opts, val_opts, int_opts, &parsed, &lydctx);"
                 "${call}, first_p, in, parse_opts | LYD_PARSE_ONLY, val_opts, int_opts, &parsed, &lydctx);")
endforeach()
replace_once([=[
        r = lyd_validate(first_p, NULL, ctx, val_opts, 0, &lydctx->node_when, &lydctx->node_types, &lydctx->meta_types,
                &lydctx->ext_val, NULL);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
]=] [=[
        /* Validation moves this pointer to the first sibling. Below a parent that
         * can be a node of the caller, not one that was parsed. */
        struct lyd_node *first = parsed.count ? parsed.dnodes[0] : NULL;

        r = lyd_validate(parent && first ? &first : first_p, NULL, ctx, val_opts, 1, NULL, NULL, NULL, NULL, NULL);
        if ((rc == LY_EVALID) && (r == LY_EINCOMPLETE)) {
            goto cleanup;
        }
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
]=])
# The place of a node in a top-level choice is among the nodes of the module that
# has the choice.
string(REPLACE "new_node->schema->module->compiled" "lysc_owner_module(new_node->schema)->compiled" source "${source}")
replace_once([=[
    if (options & LYD_DUP_WITH_FLAGS) {
        dup->flags = node->flags;
    } else {
        dup->flags = (node->flags & (LYD_DEFAULT | LYD_EXT)) | LYD_NEW;
    }
]=] [=[
    if (options & LYD_DUP_WITH_FLAGS) {
        dup->flags = node->flags;
    } else {
        dup->flags = (node->flags & (LYD_DEFAULT | LYD_EXT | CAM_IMPLICIT_CONT)) | LYD_NEW;
    }
]=])
# What validation has accepted in the source is new in the target.
replace_once([=[
                elem->flags |= LYD_NEW;
]=] [=[
                elem->flags |= LYD_NEW;
                cam_mark_imported_default(elem);
                cam_mark_new(elem);
]=])
replace_once([=[
            match_trg->flags = sibling_src->flags | ((options & LYD_MERGE_WITH_FLAGS) ? 0 : LYD_NEW);
]=] [=[
            match_trg->flags = sibling_src->flags;
            if (!(options & LYD_MERGE_WITH_FLAGS)) {
                cam_mark_new(match_trg);
            }
]=])
# The annotations of a node belong to it (RFC 7952 section 5.2.1), so they are merged too. The
# defaults of a leaf-list are in use only without given entries (RFC 7950 section 7.7.2).
replace_once([=[
/**
 * @brief Merge a source sibling into target siblings.
]=] [=[
LY_ERR cam_drop_false_defaults(struct lyd_node **tree);

/* The module of the annotation that an attribute names. */
static const struct lys_module *
cam_attr_module(const struct ly_ctx *ctx, const struct lyd_attr *attr)
{
    LY_CHECK_RET(!attr->name.module_ns, NULL);
    return (attr->format == LY_VALUE_XML) ? ly_ctx_get_module_implemented_ns(ctx, attr->name.module_ns) :
           ly_ctx_get_module_implemented(ctx, attr->name.module_name);
}

/* Add the annotations that a node does not have. They are new data. */
static LY_ERR
cam_merge_annotations(struct lyd_node *trg, const struct lyd_node *src)
{
    const struct ly_ctx *ctx = LYD_CTX(trg);
    const struct lyd_meta *meta, *old_meta;
    const struct lyd_attr *attr, *old_attr;
    const struct lyd_node *child;
    struct lyd_node *key;

    if (!src->schema) {
        LY_LIST_FOR(((const struct lyd_node_opaq *)src)->attr, attr) {
            for (old_attr = ((struct lyd_node_opaq *)trg)->attr; old_attr; old_attr = old_attr->next) {
                if ((old_attr->name.name == attr->name.name) &&
                        (cam_attr_module(ctx, old_attr) == cam_attr_module(ctx, attr))) {
                    break;
                }
            }
            LY_CHECK_RET(old_attr ? LY_SUCCESS : lyd_dup_attr_single(attr, trg, NULL));
        }
        return LY_SUCCESS;
    }
    if (src->schema->nodetype == LYS_LIST) {
        /* the keys are merged with the entry */
        for (child = lyd_child(src); child && lysc_is_key(child->schema); child = child->next) {
            if (child->meta && !lyd_find_sibling_val(lyd_child(trg), child->schema, NULL, 0, &key)) {
                LY_CHECK_RET(cam_merge_annotations(key, child));
            }
        }
    }
    LY_LIST_FOR(src->meta, meta) {
        if (lyd_meta_is_internal(meta)) {
            continue;
        }
        for (old_meta = trg->meta; old_meta && (old_meta->annotation != meta->annotation); old_meta = old_meta->next) {}
        if (!old_meta) {
            cam_mark_implicit(trg);
            LY_CHECK_RET(lyd_dup_meta_single(meta, trg, NULL));
        }
        cam_mark_new(trg);
    }
    return LY_SUCCESS;
}

/* The schema node that an opaque source node names, NULL if there is none. If an operation has
 * it on both sides, other nodes of the operation tell the side. */
const struct lysc_node *
cam_opaque_schema(const struct lyd_node *parent_trg, const struct lyd_node *src)
{
    const struct lys_module *mod = lyd_node_module(src);
    const struct lysc_node *parent = parent_trg ? parent_trg->schema : NULL, *schema;
    const struct lyd_node *iter;
    uint32_t len = strlen(LYD_NAME(src));
    uint16_t side = 0;

    if (parent_trg && !parent) {
        parent = cam_opaque_schema(parent_trg->parent, parent_trg);
    }
    LY_CHECK_RET(!mod || (parent_trg && !parent), NULL);
    if (parent && (parent->nodetype & (LYS_RPC | LYS_ACTION))) {
        side = cam_node_side(src);
        for (iter = lyd_first_sibling(src); iter && !side; iter = iter->next) {
            side = cam_node_side(iter);
        }
        for (iter = lyd_child(parent_trg); iter && !side; iter = iter->next) {
            side = cam_node_side(iter);
        }
    }
    if (side == LYS_IS_INPUT) {
        return cam_find_schema(parent, mod, LYD_NAME(src), len, 0);
    }
    if (side == LYS_IS_OUTPUT) {
        return cam_find_schema(parent, mod, LYD_NAME(src), len, LYS_GETNEXT_OUTPUT);
    }
    schema = cam_find_schema(parent, mod, LYD_NAME(src), len, 0);
    return schema ? schema : cam_find_schema(parent, mod, LYD_NAME(src), len, LYS_GETNEXT_OUTPUT);
}

/* Whether two opaque nodes are the same one, for the entries of a list this includes the content. */
ly_bool
cam_same_opaque(const struct lyd_node *node1, const struct lyd_node *node2, ly_bool is_entry)
{
    const struct lyd_node_opaq *onode1, *onode2;

    LY_CHECK_RET(node1->schema || node2->schema || strcmp(LYD_NAME(node1), LYD_NAME(node2)), 0);
    LY_CHECK_RET(lyd_node_module(node1) != lyd_node_module(node2), 0);
    if (!lyd_node_module(node1)) {
        onode1 = (const struct lyd_node_opaq *)node1;
        onode2 = (const struct lyd_node_opaq *)node2;
        LY_CHECK_RET((onode1->format != onode2->format) || (onode1->name.module_ns != onode2->name.module_ns), 0);
    }
    return !is_entry || !lyd_compare_single(node1, node2, LYD_COMPARE_FULL_RECURSION);
}

/* Find the opaque node of the target that a source node is merged with. */
static struct lyd_node *
cam_find_opaque(const struct lyd_node *first_trg, const struct lyd_node *src, const struct lysc_node *schema)
{
    const struct lyd_node *iter;
    struct lyd_node *trg;
    uint32_t count = 0, hints = ((const struct lyd_node_opaq *)src)->hints & 0x0000FFFFu;
    ly_bool is_entry;

    if (schema) {
        is_entry = (schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) ||
                ((schema->nodetype == LYS_ANYXML) && (hints != LYD_HINT_DATA) &&
                (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) ? 1 : 0;
    } else {
        /* only JSON tells it */
        is_entry = (hints != LYD_HINT_DATA) && (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST));
    }
    for (iter = src->prev; is_entry && iter->next; iter = iter->prev) {
        /* equal entries before this one have their own nodes */
        count += cam_same_opaque(iter, src, 1);
    }
    LY_LIST_FOR(lyd_first_sibling(first_trg), trg) {
        if (cam_same_opaque(trg, src, is_entry) &&
                (!cam_node_side(trg) || !cam_node_side(src) || (cam_node_side(trg) == cam_node_side(src))) &&
                !count--) {
            return trg;
        }
    }
    return NULL;
}

/* Remove the defaults of a node from the target if a given one is merged. */
static void
cam_replace_defaults(struct lyd_node **first_trg, const struct lyd_node *src, const struct lysc_node *schema)
{
    struct lyd_node *next, *trg;

    if (src->schema) {
        for ( ; src && (src->schema == schema) && (src->flags & LYD_DEFAULT); src = src->next) {}
        LY_CHECK_RET(!src || (src->schema != schema), );
    }
    LY_CHECK_RET(lyd_find_sibling_schema(*first_trg, schema, &trg), );
    for ( ; trg && (trg->schema == schema); trg = next) {
        next = trg->next;
        if (!cam_stays(trg, 0)) {
            if ((trg == *first_trg) && !trg->parent) {
                *first_trg = next;
            }
            lyd_free_tree(trg);
        }
    }
}

/* Whether two nodes are in different cases of a choice. */
static ly_bool
cam_other_case(const struct lysc_node *node1, const struct lysc_node *node2)
{
    const struct lysc_node *case1, *case2;

    for (case1 = node1->parent; case1 && (case1->nodetype & (LYS_CASE | LYS_CHOICE)); case1 = case1->parent) {
        for (case2 = node2->parent; case2 && (case2->nodetype & (LYS_CASE | LYS_CHOICE)); case2 = case2->parent) {
            LY_CHECK_RET((case1 != case2) && (case1->nodetype == LYS_CASE) && (case1->parent == case2->parent), 1);
        }
    }
    return 0;
}

/* Whether the target has given data in place of a default node: entries of the same leaf-list,
 * an opaque node, or nodes of another case. */
static ly_bool
cam_has_given(const struct lyd_node *siblings, const struct lysc_node *schema)
{
    const struct lyd_node *iter;
    const struct lysc_node *scase;

    LY_CHECK_RET(cam_has_opaque(siblings, schema), 1);
    for (scase = schema->parent; scase && (scase->nodetype == LYS_CASE); scase = scase->parent->parent) {
        LY_CHECK_RET(cam_opaque_case(siblings, scase->parent, scase), 1);
    }
    if ((schema->nodetype != LYS_LEAFLIST) && !(schema->parent && (schema->parent->nodetype == LYS_CASE))) {
        return 0;
    }
    LY_LIST_FOR(lyd_first_sibling(siblings), iter) {
        if (iter->schema && !(iter->flags & LYD_DEFAULT) &&
                (((iter->schema == schema) && (schema->nodetype == LYS_LEAFLIST)) || cam_other_case(iter->schema, schema))) {
            return 1;
        }
    }
    return 0;
}

/* Whether a default target parent is in a case that another case has replaced. */
static ly_bool
cam_in_other_case(const struct lyd_node *parent)
{
    for ( ; parent && (parent->flags & LYD_DEFAULT); parent = parent->parent) {
        if (parent->schema && cam_has_given(lyd_first_sibling(parent), parent->schema)) {
            return 1;
        }
    }
    return 0;
}

ly_bool
cam_default_unused(const struct lyd_node *siblings, const struct lyd_node *parent, const struct lysc_node *schema)
{
    return (schema && cam_has_given(siblings, schema)) || cam_in_other_case(parent);
}

/* Remove implicit descendants from a node whose defaults do not apply. */
void
cam_strip_defaults(struct lyd_node *node)
{
    struct lyd_node *child, *next;

    LY_LIST_FOR_SAFE(lyd_child_any(node), next, child) {
        if (!cam_stays(child, 0)) {
            lyd_free_tree(child);
        } else {
            cam_strip_defaults(child);
        }
    }
}

/* Whether a matched non-presence container has only new staying data in it. */
static ly_bool
cam_all_new(const struct lyd_node *node)
{
    const struct lyd_node *child;

    if (!node->schema || !lysc_is_np_cont(node->schema)) {
        return (node->flags & (LYD_NEW | CAM_CHECKED)) == LYD_NEW;
    }
    if (cam_node_has_printable_meta(node) && ((node->flags & (LYD_NEW | CAM_CHECKED)) != LYD_NEW)) {
        return 0;
    }
    LY_LIST_FOR(lyd_child(node), child) {
        if (cam_stays(child, 0) && !cam_all_new(child)) {
            return 0;
        }
    }
    return 1;
}

static const struct lyd_meta *cam_find_meta_raw_entry(const struct lyd_node *node, const struct lyd_meta *target);

/* Reconcile descendant annotations when merging anyxml/anydata: keep target annotations, add missing source ones. */
LY_ERR
cam_reconcile_node_annotations(struct lyd_node *new_node, const struct lyd_node *old_node)
{
    if (new_node->schema && old_node->schema) {
        struct lyd_meta *src_metas = NULL, *src_tail = NULL, *m, *next_m, **prev_p;
        const struct lyd_meta *old_m, *raw_m;
        ly_bool old_has_printable = 0;
        LY_ERR rc = LY_SUCCESS;

        for (old_m = old_node->meta; old_m; old_m = old_m->next) {
            if (!lyd_meta_is_internal(old_m)) {
                old_has_printable = 1;
                break;
            }
        }
        if (old_has_printable &&
                ((new_node->schema->nodetype & (LYS_CONTAINER | LYS_LIST)) ||
                (new_node->schema->nodetype == LYS_ANYDATA))) {
            const struct lyd_node *c;

            LY_LIST_FOR(lyd_child_any(new_node), c) {
                if (!c->schema && !strcmp(LYD_NAME(c), "@")) {
                    LOGVAL(LYD_CTX(new_node), new_node, LYVE_DATA, "Duplicate JSON metadata member \"@\".");
                    return LY_EEXIST;
                }
            }
        }

        prev_p = &new_node->meta;
        while ((m = *prev_p)) {
            if (lyd_meta_is_internal(m)) {
                prev_p = &m->next;
            } else {
                *prev_p = m->next;
                m->next = NULL;
                m->parent = NULL;
                if (!src_metas) {
                    src_metas = src_tail = m;
                } else {
                    src_tail->next = m;
                    src_tail = m;
                }
            }
        }

        for (old_m = old_node->meta; old_m; old_m = old_m->next) {
            struct lyd_meta **sp;
            if (lyd_meta_is_internal(old_m)) {
                continue;
            }
            sp = &src_metas;
            while ((m = *sp)) {
                if (m->annotation == old_m->annotation) {
                    struct lyd_meta *rm = (struct lyd_meta *)cam_find_meta_raw_entry(new_node, m);
                    *sp = m->next;
                    m->next = NULL;
                    if (rm) {
                        lyd_free_meta_single(rm);
                    }
                    lyd_free_meta_single(m);
                    break;
                }
                sp = &m->next;
            }
            rc = lyd_dup_meta_single(old_m, new_node, NULL);
            if (rc) {
                if (src_metas) {
                    lyd_insert_meta(new_node, src_metas, 0);
                }
                return rc;
            }
            raw_m = cam_find_meta_raw_entry(old_node, old_m);
            if (raw_m) {
                rc = lyd_dup_meta_single(raw_m, new_node, NULL);
                if (rc) {
                    if (src_metas) {
                        lyd_insert_meta(new_node, src_metas, 0);
                    }
                    return rc;
                }
            }
        }

        for (m = src_metas; m; m = next_m) {
            next_m = m->next;
            m->next = NULL;
            lyd_insert_meta(new_node, m, 0);
        }

        if ((new_node->schema->nodetype == LYS_LEAFLIST) &&
                (!new_node->prev->next || (new_node->prev->schema != new_node->schema))) {
            const struct lyd_meta *old_ll_m = cam_find_ll_meta_len_entry(old_node);
            const struct lyd_meta *new_ll_m = cam_find_ll_meta_len_entry(new_node);

            if (old_ll_m && !new_ll_m) {
                rc = lyd_dup_meta_single(old_ll_m, new_node, NULL);
                if (rc) {
                    return rc;
                }
            } else if (old_ll_m && new_ll_m) {
                const char *os = lyd_get_meta_value(old_ll_m);
                const char *ns = lyd_get_meta_value(new_ll_m);
                unsigned long olen = os ? strtoul(os, NULL, 10) : 0;
                unsigned long nlen = ns ? strtoul(ns, NULL, 10) : 0;

                if (olen > nlen) {
                    lyd_free_meta_single((struct lyd_meta *)new_ll_m);
                    rc = lyd_dup_meta_single(old_ll_m, new_node, NULL);
                    if (rc) {
                        return rc;
                    }
                }
            }
        }
    } else if (!new_node->schema && !old_node->schema) {
        const struct ly_ctx *ctx = LYD_CTX(new_node);
        struct lyd_node_opaq *new_opaq = (struct lyd_node_opaq *)new_node;
        const struct lyd_node_opaq *old_opaq = (const struct lyd_node_opaq *)old_node;
        struct lyd_attr *src_attrs = new_opaq->attr, *a, *next_a;
        const struct lyd_attr *old_a;
        LY_ERR rc;

        new_opaq->attr = NULL;
        for (a = src_attrs; a; a = a->next) {
            a->parent = NULL;
        }
        for (old_a = old_opaq->attr; old_a; old_a = old_a->next) {
            struct lyd_attr **sp = &src_attrs;
            while ((a = *sp)) {
                if ((a->name.name == old_a->name.name) &&
                        (cam_attr_module(ctx, a) == cam_attr_module(ctx, old_a))) {
                    *sp = a->next;
                    a->next = NULL;
                    lyd_free_attr_single(ctx, a);
                    break;
                }
                sp = &a->next;
            }
            rc = lyd_dup_attr_single(old_a, new_node, NULL);
            if (rc) {
                if (src_attrs) {
                    lyd_insert_attr(new_node, src_attrs);
                }
                return rc;
            }
        }
        for (a = src_attrs; a; a = next_a) {
            next_a = a->next;
            a->next = NULL;
            lyd_insert_attr(new_node, a);
        }
    }
    return LY_SUCCESS;
}

ly_bool
cam_node_has_printable_meta(const struct lyd_node *node)
{
    const struct lyd_meta *m;

    if (!node || !node->schema) {
        return 0;
    }
    for (m = node->meta; m; m = m->next) {
        if (!lyd_meta_is_internal(m)) {
            return 1;
        }
    }
    return 0;
}

static ly_bool
cam_subtree_has_printable_meta(const struct lyd_node *root)
{
    const struct lyd_node *c;

    if (!root) {
        return 0;
    }
    if (root->schema ? cam_node_has_printable_meta(root) : (((const struct lyd_node_opaq *)root)->attr != NULL)) {
        return 1;
    }
    LY_LIST_FOR(lyd_child_any(root), c) {
        if (cam_subtree_has_printable_meta(c)) {
            return 1;
        }
    }
    return 0;
}

const struct lyd_node *
cam_find_opaq_meta_sibling(const struct lyd_node *first_sib, const struct lyd_node *node)
{
    const struct lyd_node *parent = lyd_parent(node), *sib;
    const char *mod_name = node->schema->module->name, *sname = node->schema->name;
    size_t mod_len = strlen(mod_name), sname_len = strlen(sname);
    ly_bool need_prefix;

    need_prefix = !parent || !parent->schema || (parent->schema->nodetype == LYS_ANYXML) ||
            ((parent->schema->nodetype == LYS_ANYDATA) && cam_tree_in_anyxml(parent)) ||
            (node->schema->module != parent->schema->module);
    LY_LIST_FOR(first_sib, sib) {
        const char *n;
        if (sib->schema) {
            continue;
        }
        n = LYD_NAME(sib);
        if (!n || (n[0] != '@')) {
            continue;
        }
        if (need_prefix) {
            if (!strncmp(n + 1, mod_name, mod_len) && (n[1 + mod_len] == ':') &&
                    !strncmp(n + 1 + mod_len + 1, sname, sname_len) && !n[1 + mod_len + 1 + sname_len]) {
                return sib;
            }
        } else {
            if (!strncmp(n + 1, sname, sname_len) && !n[1 + sname_len]) {
                return sib;
            }
        }
    }
    return NULL;
}

static LY_ERR
cam_reconcile_any_annotations(struct lyd_node *new_first, const struct lyd_node *old_first)
{
    struct ly_set matched_old = {0};
    struct lyd_node *new_node;
    const struct lyd_node *old_iter, *old_match;
    LY_ERR rc = LY_SUCCESS;

    /* Rule B: refuse silently losing target annotations when source downgrades a modeled member to opaque. */
    LY_LIST_FOR(old_first, old_iter) {
        if (!old_iter->schema || !cam_subtree_has_printable_meta(old_iter)) {
            continue;
        }
        LY_LIST_FOR(new_first, new_node) {
            if (!new_node->schema && cam_opaq_matches_schema(new_node, old_iter->schema)) {
                LOGVAL(LYD_CTX(new_node), new_node, LYVE_DATA,
                        "Conflicting JSON metadata on \"%s\".", LYD_NAME(new_node));
                rc = LY_EEXIST;
                goto cleanup;
            }
        }
    }

    LY_LIST_FOR(new_first, new_node) {
        old_match = NULL;
        LY_LIST_FOR(old_first, old_iter) {
            if (ly_set_contains(&matched_old, (void *)old_iter, NULL)) {
                continue;
            }
            if (new_node->schema) {
                if (old_iter->schema != new_node->schema) {
                    continue;
                }
                if ((new_node->schema->nodetype == LYS_LEAFLIST) ||
                        ((new_node->schema->nodetype == LYS_LIST) && !(new_node->schema->flags & LYS_KEYLESS))) {
                    if (lyd_compare_single(new_node, old_iter, 0)) {
                        continue;
                    }
                }
                old_match = old_iter;
                break;
            } else {
                uint32_t hints = ((const struct lyd_node_opaq *)new_node)->hints & 0x0000FFFFu;
                ly_bool is_entry = (hints != LYD_HINT_DATA) && (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST));

                if (!old_iter->schema && cam_same_opaque(new_node, old_iter, is_entry)) {
                    old_match = old_iter;
                    break;
                }
            }
        }
        if (old_match) {
            LY_CHECK_GOTO(rc = ly_set_add(&matched_old, (void *)old_match, 1, NULL), cleanup);
            LY_CHECK_GOTO(rc = cam_reconcile_node_annotations(new_node, old_match), cleanup);
            if (lyd_child_any(new_node) && lyd_child_any(old_match)) {
                LY_CHECK_GOTO(rc = cam_reconcile_any_annotations(lyd_child_any(new_node), lyd_child_any(old_match)), cleanup);
            }
        }
    }

    /* Rule A: refuse duplicate "@name" JSON members when reconciled metadata collides with a literal opaque "@name". */
    LY_LIST_FOR(new_first, new_node) {
        ly_bool will_print_meta = 0;

        if (!new_node->schema) {
            continue;
        }
        if ((new_node->schema->nodetype == LYS_LEAF) || (new_node->schema->nodetype == LYS_ANYXML)) {
            will_print_meta = cam_node_has_printable_meta(new_node);
        } else if ((new_node->schema->nodetype == LYS_LEAFLIST) &&
                (!new_node->prev->next || (new_node->prev->schema != new_node->schema))) {
            const struct lyd_node *it;
            if (cam_find_ll_meta_len_entry(new_node)) {
                will_print_meta = 1;
            } else {
                for (it = new_node; it && (it->schema == new_node->schema); it = it->next) {
                    if (cam_node_has_printable_meta(it)) {
                        will_print_meta = 1;
                        break;
                    }
                }
            }
        }
        if (will_print_meta) {
            const struct lyd_node *conflict_opaq = cam_find_opaq_meta_sibling(new_first, new_node);
            if (conflict_opaq) {
                LOGVAL(LYD_CTX(new_node), new_node, LYVE_DATA,
                        "Duplicate JSON metadata member \"%s\".", LYD_NAME(conflict_opaq));
                rc = LY_EEXIST;
                goto cleanup;
            }
        }
    }

cleanup:
    ly_set_erase(&matched_old, NULL);
    return rc;
}

/**
 * @brief Merge a source sibling into target siblings.
]=])
replace_once([=[
    sibling_src = *sibling_src_p;
    if (!sibling_src->schema) {
]=] [=[
    sibling_src = *sibling_src_p;
    if (!cam_stays(sibling_src, 0) && !(options & LYD_MERGE_DEFAULTS) &&
            (cam_has_given(*first_trg, sibling_src->schema) || cam_in_other_case(parent_trg))) {
        return LY_SUCCESS;
    }
    if (sibling_src->schema && (sibling_src->schema->nodetype == LYS_LEAFLIST) &&
            (!sibling_src->prev->next || (sibling_src->prev->schema != sibling_src->schema))) {
        cam_replace_defaults(first_trg, sibling_src, sibling_src->schema);
    }
    if (!sibling_src->schema) {
]=])
# Opaque nodes of different modules can have the same name, and a leaf-list more than one.
replace_once([=[
        /* try to find the same opaque node */
        r = lyd_find_sibling_opaq_next(*first_trg, LYD_NAME(sibling_src), &match_trg);
]=] [=[
        /* try to find the same opaque node */
        schema = cam_opaque_schema(parent_trg, sibling_src);
        if (schema) {
            cam_replace_defaults(first_trg, sibling_src, schema);
        }
        match_trg = cam_find_opaque(*first_trg, sibling_src, schema);
        r = LY_SUCCESS;
]=])
replace_once([=[
    if (match_trg) {
        /* update match as needed */
]=] [=[
    if (!sibling_src->schema) {
        /* it is not in the cache */
    } else if (match_trg) {
        /* update match as needed */
]=])
# Data of the source are new also if the target has the same.
replace_once([=[
        lyd_dup_inst_free(child_dup_inst);
        LY_CHECK_RET(r);
    } else {
]=] [=[
        lyd_dup_inst_free(child_dup_inst);
        LY_CHECK_RET(r);
        if (!(options & LYD_MERGE_WITH_FLAGS) && cam_stays(sibling_src, 0) &&
                (!sibling_src->schema || !lysc_is_np_cont(sibling_src->schema) || cam_all_new(match_trg))) {
            cam_mark_new(match_trg);
        }
    } else {
]=])
replace_once([=[
        if (!(options & LYD_MERGE_WITH_FLAGS)) {
            /* set LYD_NEW for all the new nodes, required for validation */
]=] [=[
        if (!(options & LYD_MERGE_DEFAULTS) && dup_src->schema && (dup_src->flags & LYD_DEFAULT) &&
                (cam_has_given(*first_trg, dup_src->schema) || cam_in_other_case(parent_trg))) {
            cam_strip_defaults(dup_src);
        }
        if (!(options & LYD_MERGE_WITH_FLAGS)) {
            /* set LYD_NEW for all the new nodes, required for validation */
]=])
replace_once([=[
        if (lyds->rbn) {
            /* insert node and try to reuse free lyds data */
]=] [=[
        if (cam_stays(dup_src, 0)) {
            cam_mark_implicit(parent_trg);
        }
        if (lyds->rbn) {
            /* insert node and try to reuse free lyds data */
]=])
replace_once([=[
    if (match_trg) {
        /* call callback */
]=] [=[
    if (match_trg) {
        if (match_trg->schema && (match_trg->schema->nodetype == LYS_CONTAINER) &&
                sibling_src->schema && !(sibling_src->flags & CAM_IMPLICIT_CONT)) {
            struct lyd_node *cam_p;

            for (cam_p = match_trg; cam_p; cam_p = lyd_parent(cam_p)) {
                if (cam_p->schema && (cam_p->schema->nodetype == LYS_CONTAINER)) {
                    cam_p->flags &= ~CAM_IMPLICIT_CONT;
                }
            }
        }
        LY_CHECK_RET(cam_merge_annotations(match_trg, sibling_src));

        /* call callback */
]=])
replace_once([=[
    lyd_dup_inst_free(dup_inst);
    return ret;
]=] [=[
    lyd_dup_inst_free(dup_inst);
    if (!ret && !(options & LYD_MERGE_DEFAULTS)) {
        ret = cam_drop_false_defaults(target);
    }
    return ret;
]=])
# Validation passes the first node of a module, not that of the whole data, to search only
# there. A default without a node to insert before was put after the module before this one.
# Opaque siblings of the same module and name stay grouped together in user order.
replace_once([=[
static void
lyd_insert_node_last(struct lyd_node *parent, struct lyd_node **first_sibling, struct lyd_node *node)
{
    struct lyd_node *anchor;

    assert(first_sibling && node);

    if (*first_sibling) {
        /* keep some order: data nodes, ext nodes, opaque nodes */
        anchor = (*first_sibling)->prev;
        if (node->flags & LYD_EXT) {
]=] [=[
ly_bool cam_same_opaque(const struct lyd_node *node1, const struct lyd_node *node2, ly_bool is_entry);
const struct lysc_node *cam_opaque_schema(const struct lyd_node *parent_trg, const struct lyd_node *src);

ly_bool
cam_tree_in_anyxml(const struct lyd_node *node)
{
    for ( ; node; node = lyd_parent(node)) {
        if (node->schema && (node->schema->nodetype == LYS_ANYXML)) {
            return 1;
        }
    }
    return 0;
}

static ly_bool
cam_stays_in_any(const struct lyd_node *node, const struct lys_module *module, ly_bool any_in_mod)
{
    const struct lyd_node *child;

    LY_CHECK_RET(!node->schema, 1);
    LY_CHECK_RET(!any_in_mod && module && (lyd_owner_module(node) != module), 1);
    LY_CHECK_RET(!(node->flags & LYD_DEFAULT), 1);
    LY_CHECK_RET(cam_node_has_printable_meta(node), 1);
    LY_CHECK_RET(node->schema->nodetype != LYS_CONTAINER, 0);
    LY_CHECK_RET(!(node->flags & CAM_IMPLICIT_CONT), 1);
    LY_LIST_FOR(lyd_child_any(node), child) {
        LY_CHECK_RET(cam_stays_in_any(child, module, any_in_mod), 1);
    }
    return 0;
}

static void
cam_strip_any_sub(struct lyd_node *node, const struct lys_module *module, ly_bool any_in_mod)
{
    struct lyd_node *child, *next;

    LY_LIST_FOR_SAFE(lyd_child_any(node), next, child) {
        if (!cam_stays_in_any(child, module, any_in_mod)) {
            lyd_free_tree(child);
        } else {
            ly_bool sub_in_mod = any_in_mod || !module ||
                    (child->schema && (child->schema->nodetype & LYD_NODE_ANY) && (lyd_owner_module(child) == module));
            cam_strip_any_sub(child, module, sub_in_mod);
        }
    }
}

void
cam_strip_any_defaults(struct lyd_node *first, const struct lys_module *module)
{
    struct lyd_node *root, *node;

    if (!first) {
        return;
    }
    LY_LIST_FOR(lyd_first_sibling(first), root) {
        LYD_TREE_DFS_BEGIN(root, node) {
            if (node->schema && (node->schema->nodetype & LYD_NODE_ANY)) {
                cam_strip_any_sub(node, module, !module || (lyd_owner_module(node) == module));
                LYD_TREE_DFS_continue = 1;
            }
            LYD_TREE_DFS_END(root, node);
        }
    }
}

ly_bool
cam_is_empty_json_array_opaq(const struct lyd_node *node)
{
    const struct lyd_node_opaq *o = (const struct lyd_node_opaq *)node;
    const char *p;

    if (!node || node->schema || !(o->hints & 0x00080000u) || !o->value || (o->value[0] != '[')) {
        return 0;
    }
    for (p = o->value + 1; (*p == ' ') || (*p == '\t') || (*p == '\n') || (*p == '\r'); ++p) {}
    return (p[0] == ']') && !p[1];
}

const struct lysc_node *
cam_anyxml_opaq_snode(const struct lyd_node *opaq)
{
    const struct lyd_node_opaq *o = (const struct lyd_node_opaq *)opaq;
    const struct lyd_node *parent;
    const struct lysc_node *sparent, *snode;
    const struct lys_module *mod;
    const char *raw, *colon;

    if (!opaq || opaq->schema || !(parent = lyd_parent(opaq)) || !parent->schema) {
        return NULL;
    }
    raw = o->name.name;
    if (!raw || !raw[0] || (raw[0] == '@')) {
        return NULL;
    }
    if (o->name.module_name) {
        if (parent->schema->nodetype & (LYS_ANYXML | LYS_ANYDATA)) {
            mod = ly_ctx_get_module_implemented(LYD_CTX(parent), o->name.module_name);
            return mod ? cam_find_schema(NULL, mod, raw, strlen(raw), 0) : NULL;
        }
        return cam_opaque_schema(parent, opaq);
    }
    colon = strchr(raw, ':');
    if (parent->schema->nodetype & (LYS_ANYXML | LYS_ANYDATA)) {
        if (!colon || (colon == raw) || !colon[1]) {
            return NULL;
        }
        mod = ly_ctx_get_module_implemented2(LYD_CTX(parent), raw, colon - raw);
        return mod ? cam_find_schema(NULL, mod, colon + 1, strlen(colon + 1), 0) : NULL;
    }
    sparent = parent->schema;
    if (colon) {
        if ((colon == raw) || !colon[1]) {
            return NULL;
        }
        mod = ly_ctx_get_module_implemented2(LYD_CTX(parent), raw, colon - raw);
        if (!mod || (mod == sparent->module)) {
            return NULL;
        }
        snode = cam_find_schema(sparent, mod, colon + 1, strlen(colon + 1), 0);
        return snode ? snode : cam_find_schema(sparent, mod, colon + 1, strlen(colon + 1), LYS_GETNEXT_OUTPUT);
    }
    mod = sparent->module;
    snode = cam_find_schema(sparent, mod, raw, strlen(raw), 0);
    return snode ? snode : cam_find_schema(sparent, mod, raw, strlen(raw), LYS_GETNEXT_OUTPUT);
}

ly_bool
cam_opaq_matches_schema(const struct lyd_node *opaq, const struct lysc_node *schema)
{
    const struct lyd_node_opaq *o;
    const struct lyd_node *parent;

    if (!opaq || opaq->schema || !schema) {
        return 0;
    }
    o = (const struct lyd_node_opaq *)opaq;
    parent = lyd_parent(opaq);
    if (o->name.module_name) {
        return (lyd_node_module(opaq) == schema->module) && !strcmp(LYD_NAME(opaq), schema->name);
    }
    if (!cam_tree_in_anyxml(parent)) {
        if (o->format == LY_VALUE_JSON) {
            ly_bool need_prefix = !parent || !parent->schema || (schema->module != parent->schema->module);
            const char *raw = o->name.name;

            if (!raw) {
                return 0;
            }
            if (!need_prefix) {
                return !strcmp(raw, schema->name);
            } else {
                size_t mod_len = strlen(schema->module->name);
                size_t name_len = strlen(schema->name);

                return !strncmp(raw, schema->module->name, mod_len) && (raw[mod_len] == ':') &&
                        !strncmp(raw + mod_len + 1, schema->name, name_len) && !raw[mod_len + 1 + name_len];
            }
        }
        return (lyd_node_module(opaq) == schema->module) && !strcmp(LYD_NAME(opaq), schema->name);
    }
    return cam_anyxml_opaq_snode(opaq) == schema;
}

static const char *
cam_find_json_raw(const struct lyd_node *node)
{
    const struct lyd_meta *m;

    if (!node || !node->schema) {
        return NULL;
    }
    for (m = node->meta; m; m = m->next) {
        if (!strcmp(m->annotation->module->name, "yang") && !strcmp(m->name, "cam_json_raw")) {
            return lyd_get_meta_value(m);
        }
    }
    return NULL;
}

static const struct lyd_meta *
cam_find_meta_raw_entry(const struct lyd_node *node, const struct lyd_meta *target)
{
    const struct lyd_meta *m;
    size_t mod_len, name_len;

    if (!node || !node->schema || !target) {
        return NULL;
    }
    mod_len = strlen(target->annotation->module->name);
    name_len = strlen(target->name);
    for (m = node->meta; m; m = m->next) {
        const char *v;
        if (strcmp(m->annotation->module->name, "yang") || strcmp(m->name, "cam_meta_raw")) {
            continue;
        }
        v = lyd_get_meta_value(m);
        if (v && !strncmp(v, target->annotation->module->name, mod_len) && (v[mod_len] == ':') &&
                !strncmp(v + mod_len + 1, target->name, name_len) && (v[mod_len + 1 + name_len] == '|')) {
            return m;
        }
    }
    return NULL;
}

static const char *
cam_find_meta_json_raw(const struct lyd_node *node, const struct lyd_meta *target)
{
    const struct lyd_meta *m = cam_find_meta_raw_entry(node, target);

    if (!m) {
        return NULL;
    }
    return lyd_get_meta_value(m) + strlen(target->annotation->module->name) + 1 + strlen(target->name) + 1;
}

const struct lyd_meta *
cam_find_ll_meta_len_entry(const struct lyd_node *node)
{
    const struct lyd_meta *m;

    if (!node || !node->schema) {
        return NULL;
    }
    for (m = node->meta; m; m = m->next) {
        if (!strcmp(m->annotation->module->name, "yang") && !strcmp(m->name, "cam_ll_meta_len")) {
            return m;
        }
    }
    return NULL;
}

static const char *
cam_find_ll_meta_len(const struct lyd_node *node)
{
    const struct lyd_meta *m = cam_find_ll_meta_len_entry(node);

    return m ? lyd_get_meta_value(m) : NULL;
}

static uint32_t
cam_effective_ll_meta_len(const struct lyd_node *first_ll)
{
    const struct lyd_node *iter;
    const struct lyd_meta *m;
    const char *len_str = cam_find_ll_meta_len(first_ll);
    uint32_t total = 0, highest = 0, stored = 0;

    for (iter = first_ll; iter && (iter->schema == first_ll->schema); iter = iter->next) {
        total++;
        for (m = iter->meta; m; m = m->next) {
            if (!lyd_meta_is_internal(m)) {
                highest = total;
                break;
            }
        }
    }
    if (len_str) {
        stored = (uint32_t)strtoul(len_str, NULL, 10);
        if (stored < highest) {
            stored = highest;
        }
        if (stored > total) {
            stored = total;
        }
        return stored;
    }
    return highest ? total : UINT32_MAX;
}

static LY_ERR
cam_compare_any_meta(const struct lyd_node *node1, const struct lyd_node *node2)
{
    if (node1->schema && node2->schema) {
        const struct lyd_meta *m1, *m2;
        uint32_t c1 = 0, c2 = 0;

        for (m1 = node1->meta; m1; m1 = m1->next) {
            if (!lyd_meta_is_internal(m1)) {
                c1++;
            }
        }
        for (m2 = node2->meta; m2; m2 = m2->next) {
            if (!lyd_meta_is_internal(m2)) {
                c2++;
            }
        }
        if (c1 != c2) {
            return LY_ENOT;
        }
        for (m1 = node1->meta; m1; m1 = m1->next) {
            ly_bool matched = 0;
            if (lyd_meta_is_internal(m1)) {
                continue;
            }
            for (m2 = node2->meta; m2; m2 = m2->next) {
                if (lyd_meta_is_internal(m2)) {
                    continue;
                }
                if (LYD_CTX(node1) == LYD_CTX(node2)) {
                    if ((m1->annotation == m2->annotation) && !lyd_compare_meta(m1, m2)) {
                        if (cam_tree_in_anyxml(lyd_parent(node1)) && cam_tree_in_anyxml(lyd_parent(node2))) {
                            const char *mr1 = cam_find_meta_json_raw(node1, m1);
                            const char *mr2 = cam_find_meta_json_raw(node2, m2);
                            if ((!!mr1 != !!mr2) || (mr1 && strcmp(mr1, mr2))) {
                                return LY_ENOT;
                            }
                        }
                        matched = 1;
                        break;
                    }
                } else if (!strcmp(m1->annotation->module->name, m2->annotation->module->name) &&
                        !strcmp(m1->name, m2->name) &&
                        !strcmp(lyd_get_meta_value(m1), lyd_get_meta_value(m2))) {
                    if (cam_tree_in_anyxml(lyd_parent(node1)) && cam_tree_in_anyxml(lyd_parent(node2))) {
                        const char *mr1 = cam_find_meta_json_raw(node1, m1);
                        const char *mr2 = cam_find_meta_json_raw(node2, m2);
                        if ((!!mr1 != !!mr2) || (mr1 && strcmp(mr1, mr2))) {
                            return LY_ENOT;
                        }
                    }
                    matched = 1;
                    break;
                }
            }
            if (!matched) {
                return LY_ENOT;
            }
        }
        if ((node1->schema->nodetype & LYD_NODE_TERM) && cam_tree_in_anyxml(node1) && cam_tree_in_anyxml(node2)) {
            const char *raw1 = cam_find_json_raw(node1);
            const char *raw2 = cam_find_json_raw(node2);
            if ((!!raw1 != !!raw2) || (raw1 && strcmp(raw1, raw2))) {
                return LY_ENOT;
            }
        }
        if ((node1->schema->nodetype == LYS_LEAFLIST) &&
                cam_tree_in_anyxml(lyd_parent(node1)) && cam_tree_in_anyxml(lyd_parent(node2)) &&
                (!node1->prev->next || (node1->prev->schema != node1->schema)) &&
                (!node2->prev->next || (node2->prev->schema != node2->schema))) {
            if (cam_effective_ll_meta_len(node1) != cam_effective_ll_meta_len(node2)) {
                return LY_ENOT;
            }
        }
    } else if (!node1->schema && !node2->schema) {
        const struct lyd_attr *a1, *a2;
        uint32_t c1 = 0, c2 = 0;

        for (a1 = ((const struct lyd_node_opaq *)node1)->attr; a1; a1 = a1->next) {
            c1++;
        }
        for (a2 = ((const struct lyd_node_opaq *)node2)->attr; a2; a2 = a2->next) {
            c2++;
        }
        if (c1 != c2) {
            return LY_ENOT;
        }
        for (a1 = ((const struct lyd_node_opaq *)node1)->attr; a1; a1 = a1->next) {
            ly_bool matched = 0;
            for (a2 = ((const struct lyd_node_opaq *)node2)->attr; a2; a2 = a2->next) {
                if ((a1->format == a2->format) && (a1->hints == a2->hints) &&
                        !strcmp(a1->name.name, a2->name.name) &&
                        ((!a1->name.module_ns && !a2->name.module_ns) ||
                        (a1->name.module_ns && a2->name.module_ns && !strcmp(a1->name.module_ns, a2->name.module_ns))) &&
                        ((!a1->value && !a2->value) || (a1->value && a2->value && !strcmp(a1->value, a2->value)))) {
                    matched = 1;
                    break;
                }
            }
            if (!matched) {
                return LY_ENOT;
            }
        }
    }
    return LY_SUCCESS;
}

static uint32_t
cam_opaq_json_kind(const struct lyd_node_opaq *opaq)
{
    uint32_t raw_hints = opaq->hints & 0x0000FFFFu;
    uint32_t hints = (raw_hints == LYD_HINT_DATA) ? 0 : raw_hints;
    uint32_t arr = hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST);

    if (opaq->child || (hints & (LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST))) {
        return 1u | (arr << 8);
    }
    if (hints & LYD_VALHINT_EMPTY) {
        return 2u | (arr << 8);
    }
    if (opaq->hints & 0x00080000u) {
        return 3u | (arr << 8);
    }
    if (opaq->hints & 0x00040000u) {
        return 4u | (arr << 8);
    }
    if (!(hints & (LYD_VALHINT_STRING | LYD_VALHINT_OCTNUM | LYD_VALHINT_HEXNUM | LYD_VALHINT_NUM64))) {
        if (hints & LYD_VALHINT_EMPTY) {
            return 8u | (arr << 8);
        }
        if ((hints & LYD_VALHINT_BOOLEAN) && opaq->value &&
                (!strcmp(opaq->value, "true") || !strcmp(opaq->value, "false"))) {
            return 5u | (arr << 8);
        }
        if ((hints & LYD_VALHINT_DECNUM) && opaq->value && opaq->value[0]) {
            return 6u | (arr << 8);
        }
    }
    return 7u | (arr << 8);
}

static void
lyd_insert_node_last(struct lyd_node *parent, struct lyd_node **first_sibling, struct lyd_node *node)
{
    struct lyd_node *anchor, *first, *iter;

    assert(first_sibling && node);

    if (*first_sibling) {
        /* keep some order: data nodes, ext nodes, opaque nodes */
        first = lyd_first_sibling(*first_sibling);
        anchor = first->prev;
        if (!node->schema) {
            node->parent = first->parent;
            for (iter = anchor; iter && !iter->schema; iter = (iter == first) ? NULL : iter->prev) {
                if (cam_same_opaque(iter, node, 0)) {
                    anchor = iter;
                    break;
                }
            }
        } else if (node->flags & LYD_EXT) {
]=])
replace_once("            lyd_insert_after_node(first_sibling, anchor, node);"
             "            lyd_insert_after_node(&first, anchor, node);")
replace_once([=[
            assert(!(*first_sibling_p)->prev->next);
            (*first_sibling_p)->prev = node;
]=] [=[
            lyd_first_sibling(*first_sibling_p)->prev = node;
]=])
# Opaque nodes compare their names/modules and JSON scalar/object/array/null kinds;
# settled union values compare their resolved member types (RFC 7951 section 6.10).
replace_once([=[
    if (opaq1 && opaq2 && (opaq1->format == LY_VALUE_XML) && (opaq2->format == LY_VALUE_XML)) {
]=] [=[
    if (node1->schema && node2->schema && (LYD_CTX(node1) == LYD_CTX(node2))) {
        const struct lysc_type *type1 = ((const struct lysc_node_leaf *)node1->schema)->type;
        const struct lysc_type *type2 = ((const struct lysc_node_leaf *)node2->schema)->type;
        struct lyd_value *v1 = &((struct lyd_node_term *)node1)->value;
        struct lyd_value *v2 = &((struct lyd_node_term *)node2)->value;

        if ((type1 == type2) && (v1->realtype->basetype == LY_TYPE_UNION) &&
                (v2->realtype->basetype == LY_TYPE_UNION) &&
                cam_keeps_type(type1, v1) && cam_keeps_type(type2, v2)) {
            while ((v1->realtype->basetype == LY_TYPE_UNION) && (v2->realtype->basetype == LY_TYPE_UNION)) {
                if (v1->subvalue->value.realtype != v2->subvalue->value.realtype) {
                    return LY_ENOT;
                }
                v1 = &v1->subvalue->value;
                v2 = &v2->subvalue->value;
            }
        }
    }
    if (opaq1 && opaq2) {
        if ((opaq1->hints & (0x00040000u | 0x00080000u)) !=
                (opaq2->hints & (0x00040000u | 0x00080000u))) {
            return LY_ENOT;
        }
        if ((opaq1->format == LY_VALUE_JSON) && (opaq2->format == LY_VALUE_JSON) &&
                (cam_opaq_json_kind(opaq1) != cam_opaq_json_kind(opaq2))) {
            return LY_ENOT;
        }
    }
    if (opaq1 && opaq2 && (opaq1->format == LY_VALUE_XML) && (opaq2->format == LY_VALUE_XML)) {
]=])
replace_once([=[
        } else {
            if (node1->schema != node2->schema) {
                return LY_ENOT;
            }
        }
    } else {
        /* different contexts */
        if (!lyd_compare_schema_equal(node1->schema, node2->schema, 0)) {
            return LY_ENOT;
        }
]=] [=[
        } else {
            if (node1->schema != node2->schema) {
                return LY_ENOT;
            }
            if (!node1->schema && !cam_same_opaque(node1, node2, 0)) {
                return LY_ENOT;
            }
        }
    } else {
        /* different contexts */
        if (!lyd_compare_schema_equal(node1->schema, node2->schema, 0)) {
            return LY_ENOT;
        }
        if (!node1->schema && !node2->schema && strcmp(LYD_NAME(node1), LYD_NAME(node2))) {
            return LY_ENOT;
        }
]=])
# Compare both sides for NULL child/value on anyxml/anydata (avoiding NULL strlen on JSON null vs "")
# and distinguish JSON null, arrays, numbers, and booleans from empty objects and strings.
# Preserve insertion order of modeled lists and leaf-lists inside anyxml (keys still first),
# and compare metadata, original JSON string literals, and positional array order inside anyxml/anydata.
replace_once([=[
    } else if (lyds_is_supported(node) &&
            (lyd_find_sibling_schema(first_sibling, node->schema, &leader) == LY_SUCCESS)) {
]=] [=[
    } else if (!cam_tree_in_anyxml(parent) && lyds_is_supported(node) &&
            (lyd_find_sibling_schema(first_sibling, node->schema, &leader) == LY_SUCCESS)) {
]=])
replace_once([=[
    if (!(options & LYD_COMPARE_OPAQ) && (node1->hash != node2->hash)) {
        return LY_ENOT;
    }
    /* equal hashes do not mean equal nodes, they can be just in collision so the nodes must be checked explicitly */
]=] [=[
    if (!(options & LYD_COMPARE_OPAQ) && (node1->hash != node2->hash)) {
        return LY_ENOT;
    }
    if (options & 0x80000000u) {
        LY_CHECK_RET(cam_compare_any_meta(node1, node2));
    }
    /* equal hashes do not mean equal nodes, they can be just in collision so the nodes must be checked explicitly */
]=])
replace_once([=[
            if (!any1->child && !any1->value && !any2->child && !any2->value) {
                /* empty */
                return LY_SUCCESS;
            }
            if ((any1->child && !any2->child) || (any1->value && !any2->value)) {
                /* different value type */
                return LY_ENOT;
            }
            if (any1->child) {
                return lyd_compare_siblings_(any1->child, any2->child, options, 1);
            } else {
]=] [=[
            if ((any1->hints & (LYD_VALHINT_EMPTY | LYD_VALHINT_DECNUM | LYD_VALHINT_BOOLEAN |
                    LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) !=
                    (any2->hints & (LYD_VALHINT_EMPTY | LYD_VALHINT_DECNUM | LYD_VALHINT_BOOLEAN |
                    LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) {
                return LY_ENOT;
            }
            if (!any1->child && !any1->value && !any2->child && !any2->value) {
                /* empty */
                return LY_SUCCESS;
            }
            if ((!!any1->child != !!any2->child) || (!!any1->value != !!any2->value)) {
                /* different value type */
                return LY_ENOT;
            }
            if (any1->child) {
                return lyd_compare_siblings_(any1->child, any2->child, options | 0x80000000u, 1);
            } else {
]=])
replace_once([=[
        if (node1->schema && (((node1->schema->nodetype == LYS_LIST) && !(node1->schema->flags & LYS_KEYLESS)) ||
                ((node1->schema->nodetype == LYS_LEAFLIST) && (node1->schema->flags & LYS_CONFIG_W))) &&
                (node1->schema->flags & LYS_ORDBY_SYSTEM)) {
]=] [=[
        if ((!(options & 0x80000000u) || !cam_tree_in_anyxml(node1)) &&
                node1->schema && (((node1->schema->nodetype == LYS_LIST) && !(node1->schema->flags & LYS_KEYLESS)) ||
                ((node1->schema->nodetype == LYS_LEAFLIST) && (node1->schema->flags & LYS_CONFIG_W))) &&
                (node1->schema->flags & LYS_ORDBY_SYSTEM)) {
]=])
# Reconcile descendant annotations when merging anyxml/anydata, and restore canonical child
# order when unlinking a modeled subtree out of anyxml into ordinary data.
replace_once([=[
LIBYANG_API_DEF LY_ERR
lyd_unlink_tree(struct lyd_node *node)
{
    LY_CHECK_RET(lyd_unlink_check(node));
    lyd_unlink(node);

    return LY_SUCCESS;
}
]=] [=[
static void
cam_strip_anyxml_raw_meta(struct lyd_node *node)
{
    struct lyd_meta *m, *next;

    for (m = node->meta; m; m = next) {
        next = m->next;
        if (!strcmp(m->annotation->module->name, "yang") &&
                (!strcmp(m->name, "cam_json_raw") || !strcmp(m->name, "cam_meta_raw") ||
                !strcmp(m->name, "cam_ll_meta_len"))) {
            lyd_free_meta_single(m);
        }
    }
}

static LY_ERR
cam_detach_seen_add(const struct ly_ctx *ctx, const struct lyd_node *err_node, char ***seen_p,
        uint32_t *seen_count_p, char *name)
{
    char **tmp;
    uint32_t i;

    if (!name) {
        LOGMEM(ctx);
        return LY_EMEM;
    }
    for (i = 0; i < *seen_count_p; ++i) {
        if (!strcmp((*seen_p)[i], name)) {
            LOGVAL(ctx, err_node, LYVE_DATA, "Duplicate JSON member \"%s\" after detaching from anyxml.", name);
            free(name);
            return LY_EEXIST;
        }
    }
    tmp = realloc(*seen_p, (*seen_count_p + 1) * sizeof *tmp);
    if (!tmp) {
        free(name);
        LOGMEM(ctx);
        return LY_EMEM;
    }
    *seen_p = tmp;
    (*seen_p)[(*seen_count_p)++] = name;
    return LY_SUCCESS;
}

static ly_bool
cam_detach_is_xml_ws(const char *val)
{
    for ( ; val && *val; ++val) {
        if ((*val != ' ') && (*val != '\t') && (*val != '\n') && (*val != '\r')) {
            return 0;
        }
    }
    return 1;
}

static uint32_t
cam_detach_opaq_hints(const struct lyd_node *parent, const struct lyd_node_opaq *node)
{
    const struct lysc_node *snode;
    uint32_t raw_hints = node->hints & 0x0000FFFFu;
    uint32_t hints = (raw_hints == LYD_HINT_DATA) ? 0 : raw_hints;

    if (node->format == LY_VALUE_XML) {
        snode = cam_opaque_schema(parent, &node->node);
        if (snode && (snode->nodetype == LYS_LEAFLIST) && !node->child) {
            hints = (hints & ~(LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER)) | LYD_NODEHINT_LEAFLIST;
        } else if (snode && (snode->nodetype == LYS_LIST) && (node->child || cam_detach_is_xml_ws(node->value))) {
            hints = (hints & ~(LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_CONTAINER)) | LYD_NODEHINT_LIST;
        } else if (snode && (snode->nodetype & (LYS_CONTAINER | LYS_ANYDATA)) &&
                (node->child || cam_detach_is_xml_ws(node->value))) {
            hints = (hints & ~(LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) | LYD_NODEHINT_CONTAINER;
        }
    }
    if ((hints & (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST)) == (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST)) {
        hints &= node->child ? ~LYD_NODEHINT_LEAFLIST : ~LYD_NODEHINT_LIST;
    }
    return hints;
}

static ly_bool
cam_will_strip_empty_anyxml_opaq(const struct lyd_node *parent, const struct lyd_node *child)
{
    const struct lysc_node *snode;
    const char *cname;
    const struct lyd_node *sib;

    if (!cam_is_empty_json_array_opaq(child)) {
        return 0;
    }
    snode = cam_anyxml_opaq_snode(child);
    if (snode && (snode->nodetype & (LYS_LEAFLIST | LYS_LIST))) {
        return 1;
    }
    cname = LYD_NAME(child);
    if (cname && (cname[0] == '@') && cname[1]) {
        LY_LIST_FOR(lyd_child_any(parent), sib) {
            if ((sib != child) && cam_is_empty_json_array_opaq(sib) && !strcmp(LYD_NAME(sib), cname + 1)) {
                snode = cam_anyxml_opaq_snode(sib);
                if (snode && (snode->nodetype == LYS_LEAFLIST)) {
                    return 1;
                }
            }
        }
    }
    return 0;
}

ly_bool
cam_is_yang_ident_len(const char *s, size_t len)
{
    size_t i;

    if (!s || !len) {
        return 0;
    }
    if (!(((s[0] >= 'A') && (s[0] <= 'Z')) || ((s[0] >= 'a') && (s[0] <= 'z')) || (s[0] == '_'))) {
        return 0;
    }
    for (i = 1; i < len; ++i) {
        if (!(((s[i] >= 'A') && (s[i] <= 'Z')) || ((s[i] >= 'a') && (s[i] <= 'z')) ||
                ((s[i] >= '0') && (s[i] <= '9')) || (s[i] == '_') || (s[i] == '-') || (s[i] == '.'))) {
            return 0;
        }
    }
    return 1;
}

static ly_bool
cam_is_yang_ident(const char *s)
{
    return s && cam_is_yang_ident_len(s, strlen(s));
}

static ly_bool
cam_is_yang_qname_len(const char *s, size_t len)
{
    const char *colon;

    if (!s || !len) {
        return 0;
    }
    colon = memchr(s, ':', len);
    if (!colon) {
        return cam_is_yang_ident_len(s, len);
    }
    return cam_is_yang_ident_len(s, (size_t)(colon - s)) &&
            cam_is_yang_ident_len(colon + 1, len - (size_t)(colon - s) - 1);
}

static ly_bool
cam_is_yang_qname(const char *s)
{
    return s && cam_is_yang_qname_len(s, strlen(s));
}

static LY_ERR
cam_raw_json_skip(struct lyjson_ctx *jctx)
{
    enum LYJSON_PARSER_STATUS status = lyjson_ctx_status(jctx), cur;
    uint32_t depth = lyjson_ctx_depth(jctx);

    if (status == LYJSON_OBJECT) {
        ++depth;
        do {
            LY_CHECK_RET(lyjson_ctx_next(jctx, &cur));
        } while ((cur != LYJSON_OBJECT_CLOSED) || (depth != lyjson_ctx_depth(jctx)));
    } else if (status == LYJSON_ARRAY) {
        ++depth;
        do {
            LY_CHECK_RET(lyjson_ctx_next(jctx, &cur));
        } while ((cur != LYJSON_ARRAY_CLOSED) || (depth != lyjson_ctx_depth(jctx)));
    }
    return LY_SUCCESS;
}

static LY_ERR
cam_anydata_seen_add(const struct ly_ctx *ctx, const struct lyd_node *err_node, char ***seen_p,
        uint32_t *seen_count_p, char *name)
{
    char **tmp;
    uint32_t i;

    if (!name) {
        LOGMEM(ctx);
        return LY_EMEM;
    }
    for (i = 0; i < *seen_count_p; ++i) {
        if (!strcmp((*seen_p)[i], name)) {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Duplicate JSON member \"%s\" in anydata.", name);
            free(name);
            return LY_EVALID;
        }
    }
    tmp = realloc(*seen_p, (*seen_count_p + 1) * sizeof *tmp);
    if (!tmp) {
        free(name);
        LOGMEM(ctx);
        return LY_EMEM;
    }
    *seen_p = tmp;
    (*seen_p)[(*seen_count_p)++] = name;
    return LY_SUCCESS;
}

static LY_ERR
cam_str_list_push(const struct ly_ctx *ctx, char ***list_p, uint32_t *count_p, char *s)
{
    char **tmp;

    if (!s) {
        LOGMEM(ctx);
        return LY_EMEM;
    }
    tmp = realloc(*list_p, (*count_p + 1) * sizeof *tmp);
    if (!tmp) {
        free(s);
        LOGMEM(ctx);
        return LY_EMEM;
    }
    *list_p = tmp;
    (*list_p)[(*count_p)++] = s;
    return LY_SUCCESS;
}

static char *
cam_anydata_eff_name(const char *pmod, const struct lyd_node *node)
{
    if (node->schema) {
        if (pmod && !strcmp(node->schema->module->name, pmod)) {
            return strdup(node->schema->name);
        } else {
            char *buf = NULL;

            return (asprintf(&buf, "%s:%s", node->schema->module->name, node->schema->name) == -1) ? NULL : buf;
        }
    } else {
        const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)node;
        const char *raw = opaq->name.name ? opaq->name.name : "";
        size_t pmod_len = pmod ? strlen(pmod) : 0;

        if (raw[0] == '@') {
            if (pmod && !opaq->name.module_name && !strncmp(raw + 1, pmod, pmod_len) &&
                    (raw[1 + pmod_len] == ':') && cam_is_yang_ident(raw + 1 + pmod_len + 1)) {
                char *buf = NULL;

                return (asprintf(&buf, "@%s", raw + 1 + pmod_len + 1) == -1) ? NULL : buf;
            }
            return strdup(raw);
        }
        if (opaq->name.module_name) {
            if (pmod && !strcmp(opaq->name.module_name, pmod)) {
                return strdup(raw);
            } else {
                char *buf = NULL;

                return (asprintf(&buf, "%s:%s", opaq->name.module_name, raw) == -1) ? NULL : buf;
            }
        }
        if (pmod && !strncmp(raw, pmod, pmod_len) && (raw[pmod_len] == ':') &&
                cam_is_yang_ident(raw + pmod_len + 1)) {
            return strdup(raw + pmod_len + 1);
        }
        return strdup(raw);
    }
}

static void
cam_norm_json_num(const char **sp, size_t *lp)
{
    const char *s = *sp;
    size_t len = *lp;
    const char *dot = memchr(s, '.', len);

    if (dot) {
        size_t dot_pos = (size_t)(dot - s);

        while ((len > dot_pos + 1) && (s[len - 1] == '0')) {
            --len;
        }
        if (len == dot_pos + 1) {
            --len;
        }
    }
    if ((len == 2) && (s[0] == '-') && (s[1] == '0')) {
        ++s;
        --len;
    }
    *sp = s;
    *lp = len;
}

static ly_bool
cam_json_num_equal(const char *s1, size_t len1, const char *s2, size_t len2)
{
    cam_norm_json_num(&s1, &len1);
    cam_norm_json_num(&s2, &len2);
    return (len1 == len2) && (!len1 || !memcmp(s1, s2, len1));
}

static LY_ERR
cam_validate_known_json_annotation(const struct ly_ctx *ctx, const struct lyd_node *err_node,
        const char *mod_name, size_t mod_len, const char *ann_name, size_t ann_len,
        const char *val, size_t val_len, uint32_t val_hints)
{
    const struct lys_module *mod;
    struct lysc_ext_instance *ant;
    const struct lysc_type *ant_type = NULL;
    struct lyd_value stored = {0};
    ly_bool incomplete = 0;
    LY_ERR rc;

    if (!mod_name || !mod_len || !ann_name || !ann_len) {
        return LY_SUCCESS;
    }
    mod = ly_ctx_get_module_implemented2(ctx, mod_name, mod_len);
    if (!mod) {
        return LY_SUCCESS;
    }
    ant = lyd_get_meta_annotation(mod, ann_name, ann_len);
    if (!ant) {
        LOGVAL(ctx, err_node, LYVE_REFERENCE, "Annotation definition for attribute \"%.*s:%.*s\" not found.",
                (int)mod_len, mod_name, (int)ann_len, ann_name);
        return LY_EVALID;
    }
    lyplg_ext_get_storage(ant, LY_STMT_TYPE, sizeof ant_type, (const void **)&ant_type);
    if (!ant_type) {
        return LY_SUCCESS;
    }
    rc = lyd_value_store(ctx, err_node, &stored, ant_type, val ? val : "", val_len * 8, 1, 0, NULL,
            LY_VALUE_JSON, NULL, val_hints & 0x0FFFu, err_node ? err_node->schema : NULL, &incomplete);
    if (!rc) {
        LYSC_GET_TYPE_PLG(stored.realtype->plugin_ref)->free(ctx, &stored);
        return LY_SUCCESS;
    }
    return (rc == LY_EMEM) ? LY_EMEM : LY_EVALID;
}

static LY_ERR
cam_validate_anydata_raw_meta_obj(const struct ly_ctx *ctx, const struct lyd_node *err_node, struct lyjson_ctx *jctx)
{
    enum LYJSON_PARSER_STATUS status;
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    LY_ERR rc = LY_SUCCESS;

    if (lyjson_ctx_status(jctx) != LYJSON_OBJECT) {
        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Metadata value must be a JSON object in anydata.");
        return LY_EVALID;
    }
    LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    if (status == LYJSON_OBJECT_CLOSED) {
        goto cleanup;
    }
    while (status == LYJSON_OBJECT_NAME) {
        const char *mname = jctx->value;
        uint32_t mlen = jctx->value_len;
        const char *colon = memchr(mname, ':', mlen);
        char *mcopy = NULL;
        size_t mod_len, loc_len;
        const char *aval = "";
        size_t aval_len = 0;
        uint32_t ahints = 0;

        if (!colon || !cam_is_yang_ident_len(mname, (size_t)(colon - mname)) ||
                !cam_is_yang_ident_len(colon + 1, mlen - (size_t)(colon - mname) - 1)) {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid annotation name \"%.*s\" in anydata.",
                    (int)mlen, mname);
            rc = LY_EVALID;
            goto cleanup;
        }
        mod_len = (size_t)(colon - mname);
        loc_len = mlen - mod_len - 1;
        mcopy = strndup(mname, mlen);
        LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, err_node, &seen, &seen_count, mcopy), cleanup);
        mcopy = seen[seen_count - 1];

        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status == LYJSON_ARRAY) {
            LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
            if (status != LYJSON_NULL) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid array annotation value in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
            if (status != LYJSON_ARRAY_CLOSED) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid array annotation value in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            aval = "";
            aval_len = 0;
            ahints = LYD_VALHINT_EMPTY;
        } else if (status == LYJSON_STRING) {
            aval = jctx->value ? jctx->value : "";
            aval_len = jctx->value ? jctx->value_len : 0;
            ahints = LYD_VALHINT_STRING | LYD_VALHINT_NUM64;
        } else if (status == LYJSON_NUMBER) {
            aval = jctx->value ? jctx->value : "";
            aval_len = jctx->value ? jctx->value_len : 0;
            ahints = LYD_VALHINT_DECNUM;
        } else if ((status == LYJSON_TRUE) || (status == LYJSON_FALSE)) {
            aval = (status == LYJSON_TRUE) ? "true" : "false";
            aval_len = (status == LYJSON_TRUE) ? 4 : 5;
            ahints = LYD_VALHINT_BOOLEAN;
        } else {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid annotation value type %s in anydata.",
                    lyjson_token2str(status));
            rc = LY_EVALID;
            goto cleanup;
        }
        LY_CHECK_GOTO(rc = cam_validate_known_json_annotation(ctx, err_node, mcopy, mod_len,
                mcopy + mod_len + 1, loc_len, aval, aval_len, ahints), cleanup);

        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status == LYJSON_OBJECT_CLOSED) {
            break;
        }
        if (status != LYJSON_OBJECT_NEXT) {
            rc = LY_EVALID;
            goto cleanup;
        }
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return rc;
}

static LY_ERR cam_validate_anydata_raw_arr(const struct ly_ctx *ctx, const struct lyd_node *err_node,
        struct lyjson_ctx *jctx, uint32_t val_opts, ly_bool check_meta, int *out_kind_p, uint32_t *out_len_p);

static LY_ERR
cam_validate_anydata_raw_obj(const struct ly_ctx *ctx, const struct lyd_node *err_node, struct lyjson_ctx *jctx,
        uint32_t val_opts, ly_bool check_meta)
{
    enum LYJSON_PARSER_STATUS status;
    char **seen = NULL, **data_names = NULL, **meta_refs = NULL;
    int *data_kinds = NULL;
    uint32_t *data_lens = NULL, *meta_lens = NULL;
    ly_bool *meta_is_arr = NULL;
    uint32_t seen_count = 0, data_count = 0, meta_count = 0, i, j;
    LY_ERR rc = LY_SUCCESS;

    LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    if (status == LYJSON_OBJECT_CLOSED) {
        goto cleanup;
    }
    while (status == LYJSON_OBJECT_NAME) {
        const char *mname = jctx->value;
        uint32_t mlen = jctx->value_len;
        ly_bool is_meta = 0;
        char *copy;
        uint32_t cur_idx = 0;

        if (mlen && (mname[0] == '@')) {
            is_meta = 1;
            if ((mlen > 1) && !cam_is_yang_qname_len(mname + 1, mlen - 1)) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid YANG identifier \"%.*s\" in anydata.",
                        (int)mlen, mname);
                rc = LY_EVALID;
                goto cleanup;
            }
        } else if (!cam_is_yang_qname_len(mname, mlen)) {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid YANG identifier \"%.*s\" in anydata.",
                    (int)mlen, mname);
            rc = LY_EVALID;
            goto cleanup;
        }

        copy = strndup(mname, mlen);
        LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, err_node, &seen, &seen_count, copy), cleanup);

        if (check_meta) {
            if (is_meta) {
                if (mlen > 1) {
                    ly_bool *ta;
                    uint32_t *tl;

                    LY_CHECK_GOTO(rc = cam_str_list_push(ctx, &meta_refs, &meta_count,
                            strndup(mname + 1, mlen - 1)), cleanup);
                    cur_idx = meta_count - 1;
                    ta = realloc(meta_is_arr, meta_count * sizeof *ta);
                    tl = realloc(meta_lens, meta_count * sizeof *tl);
                    if (!ta || !tl) {
                        if (ta) {
                            meta_is_arr = ta;
                        }
                        if (tl) {
                            meta_lens = tl;
                        }
                        LOGMEM(ctx);
                        rc = LY_EMEM;
                        goto cleanup;
                    }
                    meta_is_arr = ta;
                    meta_lens = tl;
                    meta_is_arr[cur_idx] = 0;
                    meta_lens[cur_idx] = 0;
                }
            } else {
                int *tk;
                uint32_t *tl;

                LY_CHECK_GOTO(rc = cam_str_list_push(ctx, &data_names, &data_count, strndup(mname, mlen)), cleanup);
                cur_idx = data_count - 1;
                tk = realloc(data_kinds, data_count * sizeof *tk);
                tl = realloc(data_lens, data_count * sizeof *tl);
                if (!tk || !tl) {
                    if (tk) {
                        data_kinds = tk;
                    }
                    if (tl) {
                        data_lens = tl;
                    }
                    LOGMEM(ctx);
                    rc = LY_EMEM;
                    goto cleanup;
                }
                data_kinds = tk;
                data_lens = tl;
                data_kinds[cur_idx] = 1;
                data_lens[cur_idx] = 0;
            }
        }

        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (is_meta) {
            if (!check_meta) {
                LY_CHECK_GOTO(rc = cam_raw_json_skip(jctx), cleanup);
            } else if (mlen == 1) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_raw_meta_obj(ctx, err_node, jctx), cleanup);
            } else if (status == LYJSON_OBJECT) {
                meta_is_arr[cur_idx] = 0;
                meta_lens[cur_idx] = 0;
                LY_CHECK_GOTO(rc = cam_validate_anydata_raw_meta_obj(ctx, err_node, jctx), cleanup);
            } else if (status == LYJSON_ARRAY) {
                uint32_t mlen_arr = 0;

                meta_is_arr[cur_idx] = 1;
                LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
                if (status != LYJSON_ARRAY_CLOSED) {
                    while (1) {
                        mlen_arr++;
                        if (status == LYJSON_OBJECT) {
                            LY_CHECK_GOTO(rc = cam_validate_anydata_raw_meta_obj(ctx, err_node, jctx), cleanup);
                        } else if (status != LYJSON_NULL) {
                            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON,
                                    "Invalid metadata array element type %s in anydata.", lyjson_token2str(status));
                            rc = LY_EVALID;
                            goto cleanup;
                        }
                        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
                        if (status == LYJSON_ARRAY_CLOSED) {
                            break;
                        }
                        if (status != LYJSON_ARRAY_NEXT) {
                            rc = LY_EVALID;
                            goto cleanup;
                        }
                        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
                    }
                }
                meta_lens[cur_idx] = mlen_arr;
            } else {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid metadata value type %s in anydata.",
                        lyjson_token2str(status));
                rc = LY_EVALID;
                goto cleanup;
            }
        } else if (status == LYJSON_OBJECT) {
            if (check_meta) {
                data_kinds[cur_idx] = 3;
            }
            LY_CHECK_GOTO(rc = cam_validate_anydata_raw_obj(ctx, err_node, jctx, val_opts, check_meta), cleanup);
        } else if (status == LYJSON_ARRAY) {
            int akind = 0;
            uint32_t alen = 0;

            LY_CHECK_GOTO(rc = cam_validate_anydata_raw_arr(ctx, err_node, jctx, val_opts, check_meta,
                    &akind, &alen), cleanup);
            if (check_meta) {
                data_kinds[cur_idx] = akind;
                data_lens[cur_idx] = alen;
            }
        } else if (status == LYJSON_NULL) {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid JSON \"null\" value in anydata.");
            rc = LY_EVALID;
            goto cleanup;
        } else if ((status != LYJSON_STRING) && (status != LYJSON_NUMBER) &&
                (status != LYJSON_TRUE) && (status != LYJSON_FALSE)) {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid JSON value %s in anydata.", lyjson_token2str(status));
            rc = LY_EVALID;
            goto cleanup;
        }

        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status == LYJSON_OBJECT_CLOSED) {
            break;
        }
        if (status != LYJSON_OBJECT_NEXT) {
            rc = LY_EVALID;
            goto cleanup;
        }
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    }

    if (check_meta) {
        for (i = 0; i < meta_count; ++i) {
            ly_bool found = 0;

            for (j = 0; j < data_count; ++j) {
                if (!strcmp(data_names[j], meta_refs[i])) {
                    found = 1;
                    if (data_kinds[j] == 3) {
                        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON,
                                "Metadata \"@%s\" cannot reference a container or list node in anydata.", meta_refs[i]);
                        rc = LY_EVALID;
                        goto cleanup;
                    } else if (data_kinds[j] == 1) {
                        if (meta_is_arr[i]) {
                            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON,
                                    "Metadata for scalar \"%s\" must be a JSON object in anydata.", meta_refs[i]);
                            rc = LY_EVALID;
                            goto cleanup;
                        }
                    } else {
                        if (!meta_is_arr[i]) {
                            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON,
                                    "Metadata for leaf-list \"%s\" must be a JSON array in anydata.", meta_refs[i]);
                            rc = LY_EVALID;
                            goto cleanup;
                        }
                        if (meta_lens[i] > data_lens[j]) {
                            LOGVAL(ctx, err_node, LYVE_REFERENCE,
                                    "Metadata array \"@%s\" has more elements than its leaf-list in anydata.",
                                    meta_refs[i]);
                            rc = LY_EVALID;
                            goto cleanup;
                        }
                    }
                    break;
                }
            }
            if (!found) {
                LOGVAL(ctx, err_node, LYVE_REFERENCE,
                        "Missing JSON data instance \"%s\" to be coupled with metadata in anydata.", meta_refs[i]);
                rc = LY_EVALID;
                goto cleanup;
            }
        }
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    for (i = 0; i < data_count; ++i) {
        free(data_names[i]);
    }
    free(data_names);
    free(data_kinds);
    free(data_lens);
    for (i = 0; i < meta_count; ++i) {
        free(meta_refs[i]);
    }
    free(meta_refs);
    free(meta_is_arr);
    free(meta_lens);
    return rc;
}

static LY_ERR
cam_validate_anydata_raw_arr(const struct ly_ctx *ctx, const struct lyd_node *err_node, struct lyjson_ctx *jctx,
        uint32_t val_opts, ly_bool check_meta, int *out_kind_p, uint32_t *out_len_p)
{
    enum LYJSON_PARSER_STATUS status;
    int arr_kind = 0;
    enum LYJSON_PARSER_STATUS *seen_kinds = NULL;
    char **seen_vals = NULL;
    uint32_t *seen_lens = NULL;
    uint32_t seen_count = 0, elem_count = 0, i;
    LY_ERR rc = LY_SUCCESS;

    if (out_kind_p) {
        *out_kind_p = 0;
    }
    if (out_len_p) {
        *out_len_p = 0;
    }
    LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    if (status == LYJSON_ARRAY_CLOSED) {
        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Empty JSON array in anydata.");
        rc = LY_EVALID;
        goto cleanup;
    }
    if (status == LYJSON_NULL) {
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status != LYJSON_ARRAY_CLOSED) {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Array \"null\" member with another member in anydata.");
            rc = LY_EVALID;
        } else if (out_kind_p) {
            *out_kind_p = 1;
        }
        goto cleanup;
    }

    while (1) {
        enum LYJSON_PARSER_STATUS elem_kind = status;
        const char *v = "";
        uint32_t vlen = 0;

        elem_count++;
        if (status == LYJSON_OBJECT) {
            if (arr_kind == 2) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Mixed JSON array element types in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            arr_kind = 1;
            LY_CHECK_GOTO(rc = cam_validate_anydata_raw_obj(ctx, err_node, jctx, val_opts, check_meta), cleanup);
        } else if (status == LYJSON_ARRAY) {
            enum LYJSON_PARSER_STATUS inner;

            if (arr_kind == 1) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Mixed JSON array element types in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &inner), cleanup);
            if (inner != LYJSON_NULL) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid JSON array element type %s in anydata.",
                        lyjson_token2str(inner));
                rc = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &inner), cleanup);
            if (inner != LYJSON_ARRAY_CLOSED) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid JSON array element in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            arr_kind = 2;
            elem_kind = LYJSON_NULL;
        } else if ((status == LYJSON_STRING) || (status == LYJSON_NUMBER) ||
                (status == LYJSON_TRUE) || (status == LYJSON_FALSE)) {
            if (arr_kind == 1) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Mixed JSON array element types in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            arr_kind = 2;
            v = jctx->value ? jctx->value : "";
            vlen = jctx->value ? jctx->value_len : 0;
        } else {
            LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid JSON array element type %s in anydata.",
                    lyjson_token2str(status));
            rc = LY_EVALID;
            goto cleanup;
        }

        if ((arr_kind == 2) && !(val_opts & LYD_VALIDATE_OPERATIONAL)) {
            enum LYJSON_PARSER_STATUS *tk;
            char **tv;
            uint32_t *tl;
            char *copy;

            for (i = 0; i < seen_count; ++i) {
                if (seen_kinds[i] == elem_kind) {
                    ly_bool eq = (elem_kind == LYJSON_NUMBER) ?
                            cam_json_num_equal(seen_vals[i], seen_lens[i], v, vlen) :
                            ((seen_lens[i] == vlen) && (!vlen || !memcmp(seen_vals[i], v, vlen)));

                    if (eq) {
                        LOGVAL(ctx, err_node, LYVE_DATA, "Duplicate leaf-list value \"%.*s\" in anydata.",
                                (int)vlen, v);
                        rc = LY_EVALID;
                        goto cleanup;
                    }
                }
            }
            copy = malloc(vlen + 1);
            if (!copy) {
                LOGMEM(ctx);
                rc = LY_EMEM;
                goto cleanup;
            }
            if (vlen) {
                memcpy(copy, v, vlen);
            }
            copy[vlen] = '\0';
            tk = realloc(seen_kinds, (seen_count + 1) * sizeof *tk);
            tv = realloc(seen_vals, (seen_count + 1) * sizeof *tv);
            tl = realloc(seen_lens, (seen_count + 1) * sizeof *tl);
            if (!tk || !tv || !tl) {
                if (tk) {
                    seen_kinds = tk;
                }
                if (tv) {
                    seen_vals = tv;
                }
                if (tl) {
                    seen_lens = tl;
                }
                free(copy);
                LOGMEM(ctx);
                rc = LY_EMEM;
                goto cleanup;
            }
            seen_kinds = tk;
            seen_vals = tv;
            seen_lens = tl;
            seen_kinds[seen_count] = elem_kind;
            seen_vals[seen_count] = copy;
            seen_lens[seen_count] = vlen;
            seen_count++;
        }

        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status == LYJSON_ARRAY_CLOSED) {
            break;
        }
        if (status != LYJSON_ARRAY_NEXT) {
            rc = LY_EVALID;
            goto cleanup;
        }
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    }

    if (out_kind_p) {
        *out_kind_p = (arr_kind == 1) ? 3 : 2;
    }
    if (out_len_p) {
        *out_len_p = elem_count;
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen_vals[i]);
    }
    free(seen_vals);
    free(seen_kinds);
    free(seen_lens);
    return rc;
}

static LY_ERR
cam_validate_anydata_raw_json(const struct ly_ctx *ctx, const struct lyd_node *err_node, const char *raw_json,
        uint32_t val_opts, ly_bool check_meta)
{
    struct ly_in *in = NULL;
    struct lyjson_ctx *jctx = NULL;
    enum LYJSON_PARSER_STATUS status;
    LY_ERR rc = LY_SUCCESS;

    if (!raw_json) {
        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid empty JSON array in anydata.");
        return LY_EVALID;
    }
    LY_CHECK_GOTO(rc = ly_in_new_memory(raw_json, &in), cleanup);
    LY_CHECK_GOTO(rc = lyjson_ctx_new(ctx, in, &jctx), cleanup);
    status = lyjson_ctx_status(jctx);
    if (status != LYJSON_ARRAY) {
        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid JSON array in anydata.");
        rc = LY_EVALID;
        goto cleanup;
    }
    rc = cam_validate_anydata_raw_arr(ctx, err_node, jctx, val_opts, check_meta, NULL, NULL);

cleanup:
    lyjson_ctx_free(jctx);
    ly_in_free(in, 0);
    return rc;
}

static LY_ERR
cam_validate_anydata_raw_meta_arr(const struct ly_ctx *ctx, const struct lyd_node *err_node, const char *raw_json,
        uint32_t max_len)
{
    struct ly_in *in = NULL;
    struct lyjson_ctx *jctx = NULL;
    enum LYJSON_PARSER_STATUS status;
    uint32_t count = 0;
    LY_ERR rc = LY_SUCCESS;

    if (!raw_json) {
        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Invalid empty metadata array in anydata.");
        return LY_EVALID;
    }
    LY_CHECK_GOTO(rc = ly_in_new_memory(raw_json, &in), cleanup);
    LY_CHECK_GOTO(rc = lyjson_ctx_new(ctx, in, &jctx), cleanup);
    if (lyjson_ctx_status(jctx) != LYJSON_ARRAY) {
        LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON, "Metadata for leaf-list must be a JSON array in anydata.");
        rc = LY_EVALID;
        goto cleanup;
    }
    LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    if (status != LYJSON_ARRAY_CLOSED) {
        while (1) {
            if (++count > max_len) {
                LOGVAL(ctx, err_node, LYVE_REFERENCE,
                        "Metadata array has more elements than its leaf-list in anydata.");
                rc = LY_EVALID;
                goto cleanup;
            }
            if (status == LYJSON_OBJECT) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_raw_meta_obj(ctx, err_node, jctx), cleanup);
            } else if (status != LYJSON_NULL) {
                LOGVAL(ctx, err_node, LYVE_SYNTAX_JSON,
                        "Invalid metadata array element type %s in anydata.", lyjson_token2str(status));
                rc = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
            if (status == LYJSON_ARRAY_CLOSED) {
                break;
            }
            if (status != LYJSON_ARRAY_NEXT) {
                rc = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        }
    }

cleanup:
    lyjson_ctx_free(jctx);
    ly_in_free(in, 0);
    return rc;
}

static LY_ERR
cam_inspect_anydata_raw_array(const struct ly_ctx *ctx, const char *raw_json, ly_bool *is_single_empty_p,
        ly_bool *is_obj_arr_p, uint32_t *len_p)
{
    struct ly_in *in = NULL;
    struct lyjson_ctx *jctx = NULL;
    enum LYJSON_PARSER_STATUS status;
    uint32_t count = 0;
    LY_ERR rc = LY_SUCCESS;

    *is_single_empty_p = 0;
    *is_obj_arr_p = 0;
    *len_p = 0;
    if (!raw_json) {
        return LY_EVALID;
    }
    LY_CHECK_GOTO(rc = ly_in_new_memory(raw_json, &in), cleanup);
    LY_CHECK_GOTO(rc = lyjson_ctx_new(ctx, in, &jctx), cleanup);
    if (lyjson_ctx_status(jctx) != LYJSON_ARRAY) {
        rc = LY_EVALID;
        goto cleanup;
    }
    LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    if (status == LYJSON_NULL) {
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status == LYJSON_ARRAY_CLOSED) {
            *is_single_empty_p = 1;
            goto cleanup;
        }
        rc = LY_EVALID;
        goto cleanup;
    }
    if (status == LYJSON_ARRAY_CLOSED) {
        rc = LY_EVALID;
        goto cleanup;
    }
    if (status == LYJSON_OBJECT) {
        *is_obj_arr_p = 1;
    }
    while (1) {
        count++;
        if ((status == LYJSON_OBJECT) || (status == LYJSON_ARRAY)) {
            LY_CHECK_GOTO(rc = cam_raw_json_skip(jctx), cleanup);
        }
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
        if (status == LYJSON_ARRAY_CLOSED) {
            break;
        }
        if (status != LYJSON_ARRAY_NEXT) {
            rc = LY_EVALID;
            goto cleanup;
        }
        LY_CHECK_GOTO(rc = lyjson_ctx_next(jctx, &status), cleanup);
    }
    *len_p = count;

cleanup:
    lyjson_ctx_free(jctx);
    ly_in_free(in, 0);
    return rc;
}

static LY_ERR
cam_validate_anydata_meta_opaq_obj(const struct ly_ctx *ctx, const struct lyd_node_opaq *opaq, ly_bool in_arr)
{
    const struct lyd_node *ann;
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    LY_ERR rc = LY_SUCCESS;

    if ((opaq->hints & (0x00040000u | 0x00080000u)) || (opaq->value && opaq->value[0]) ||
            !(opaq->hints & (in_arr ? (LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST) : LYD_NODEHINT_CONTAINER))) {
        LOGVAL(ctx, &opaq->node, LYVE_SYNTAX_JSON, "Metadata \"%s\" must be a JSON object in anydata.",
                opaq->name.name ? opaq->name.name : "");
        return LY_EVALID;
    }
    LY_LIST_FOR(opaq->child, ann) {
        const struct lyd_node_opaq *ao;
        char *aname = NULL;
        const char *mmod = NULL, *mloc = NULL, *aval = "";
        size_t mmod_len = 0, mloc_len = 0, aval_len = 0;
        uint32_t ahints = 0;

        if (ann->schema) {
            LOGVAL(ctx, ann, LYVE_SYNTAX_JSON, "Unexpected modeled annotation node in anydata.");
            rc = LY_EVALID;
            goto cleanup;
        }
        ao = (const struct lyd_node_opaq *)ann;
        if (!ao->name.name || !ao->name.name[0]) {
            LOGVAL(ctx, ann, LYVE_SYNTAX_JSON, "Empty annotation name in anydata.");
            rc = LY_EVALID;
            goto cleanup;
        }
        if (ao->name.module_name) {
            if (!cam_is_yang_ident(ao->name.module_name) || !cam_is_yang_ident(ao->name.name)) {
                LOGVAL(ctx, ann, LYVE_SYNTAX_JSON, "Invalid annotation name \"%s:%s\" in anydata.",
                        ao->name.module_name, ao->name.name);
                rc = LY_EVALID;
                goto cleanup;
            }
            mmod = ao->name.module_name;
            mmod_len = strlen(mmod);
            mloc = ao->name.name;
            mloc_len = strlen(mloc);
            if (asprintf(&aname, "%s:%s", ao->name.module_name, ao->name.name) == -1) {
                aname = NULL;
            }
        } else {
            const char *colon = strchr(ao->name.name, ':');

            if (!colon || !cam_is_yang_qname(ao->name.name)) {
                LOGVAL(ctx, ann, LYVE_SYNTAX_JSON, "Invalid annotation name \"%s\" in anydata.", ao->name.name);
                rc = LY_EVALID;
                goto cleanup;
            }
            mmod = ao->name.name;
            mmod_len = (size_t)(colon - ao->name.name);
            mloc = colon + 1;
            mloc_len = strlen(mloc);
            aname = strdup(ao->name.name);
        }
        LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, ann, &seen, &seen_count, aname), cleanup);
        if ((ao->hints & 0x00040000u) || ao->child ||
                (ao->hints & (LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST))) {
            LOGVAL(ctx, ann, LYVE_SYNTAX_JSON, "Invalid annotation value for \"%s\" in anydata.", ao->name.name);
            rc = LY_EVALID;
            goto cleanup;
        }
        if (ao->hints & 0x00080000u) {
            ly_bool single_empty = 0, obj_arr = 0;
            uint32_t arr_len = 0;

            if (cam_inspect_anydata_raw_array(ctx, ao->value, &single_empty, &obj_arr, &arr_len) || !single_empty) {
                LOGVAL(ctx, ann, LYVE_SYNTAX_JSON, "Invalid array annotation value for \"%s\" in anydata.",
                        ao->name.name);
                rc = LY_EVALID;
                goto cleanup;
            }
            aval = "";
            aval_len = 0;
            ahints = LYD_VALHINT_EMPTY;
        } else {
            aval = ao->value ? ao->value : "";
            aval_len = strlen(aval);
            ahints = ao->hints & 0x0FFFu;
        }
        LY_CHECK_GOTO(rc = cam_validate_known_json_annotation(ctx, ann, mmod, mmod_len, mloc, mloc_len,
                aval, aval_len, ahints), cleanup);
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return rc;
}

static LY_ERR cam_validate_anydata_children_impl(const struct lyd_node *parent, const struct lyd_node *first,
        uint32_t val_opts, ly_bool check_meta);

static LY_ERR
cam_validate_anydata_one(const struct lyd_node *node, uint32_t val_opts, ly_bool check_meta)
{
    const struct ly_ctx *ctx = LYD_CTX(node);
    const struct lyd_node_opaq *opaq;
    const char *raw;

    if (node->schema) {
        if (node->schema->nodetype == LYS_ANYXML) {
            return LY_SUCCESS;
        }
        return cam_validate_anydata_children_impl(node, lyd_child_any(node), val_opts, check_meta);
    }

    opaq = (const struct lyd_node_opaq *)node;
    if (opaq->format != LY_VALUE_JSON) {
        return cam_validate_anydata_children_impl(node, opaq->child, val_opts, check_meta);
    }

    raw = opaq->name.name;
    if (!raw || !raw[0]) {
        LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Empty member name in anydata.");
        return LY_EVALID;
    }
    if (raw[0] == '@') {
        if ((raw[1] && !cam_is_yang_qname(raw + 1)) ||
                (opaq->name.module_name && !cam_is_yang_ident(opaq->name.module_name))) {
            LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Invalid metadata member name \"%s\" in anydata.", raw);
            return LY_EVALID;
        }
        return LY_SUCCESS;
    }
    if (opaq->name.module_name) {
        if (!cam_is_yang_ident(opaq->name.module_name) || !cam_is_yang_ident(raw)) {
            LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Invalid YANG identifier \"%s:%s\" in anydata.",
                    opaq->name.module_name, raw);
            return LY_EVALID;
        }
    } else if (!cam_is_yang_qname(raw)) {
        LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Invalid YANG identifier \"%s\" in anydata.", raw);
        return LY_EVALID;
    }

    if (opaq->hints & 0x00040000u) {
        LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Invalid JSON \"null\" value in anydata.");
        return LY_EVALID;
    }
    if (check_meta && opaq->attr) {
        const struct lyd_attr *attr;

        LY_LIST_FOR(opaq->attr, attr) {
            const char *mmod;

            if (attr->format != LY_VALUE_JSON) {
                continue;
            }
            mmod = attr->name.module_name ? attr->name.module_name : attr->name.prefix;
            if (!mmod || !cam_is_yang_ident(mmod) || !attr->name.name || !cam_is_yang_ident(attr->name.name)) {
                LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Invalid annotation name \"%s%s%s\" in anydata.",
                        mmod ? mmod : "", mmod ? ":" : "", attr->name.name ? attr->name.name : "");
                return LY_EVALID;
            }
            if ((attr->hints & 0x00040000u) || !(attr->hints & 0x0FFFu)) {
                LOGVAL(ctx, node, LYVE_SYNTAX_JSON, "Invalid annotation value for \"%s:%s\" in anydata.",
                        mmod, attr->name.name);
                return LY_EVALID;
            }
            LY_CHECK_RET(cam_validate_known_json_annotation(ctx, node, mmod, strlen(mmod),
                    attr->name.name, strlen(attr->name.name), attr->value ? attr->value : "",
                    attr->value ? strlen(attr->value) : 0, attr->hints & 0x0FFFu));
        }
    }
    if (opaq->hints & 0x00080000u) {
        return cam_validate_anydata_raw_json(ctx, node, opaq->value, val_opts, check_meta);
    }
    if (opaq->child) {
        return cam_validate_anydata_children_impl(node, opaq->child, val_opts, check_meta);
    }
    return LY_SUCCESS;
}

static ly_bool
cam_in_xml_anydata(const struct lyd_node *parent)
{
    const struct lyd_node *cur;

    for (cur = parent; cur; cur = lyd_parent(cur)) {
        if (cur->schema) {
            if (cur->schema->nodetype == LYS_ANYXML) {
                return 0;
            }
            if (cur->schema->nodetype == LYS_ANYDATA) {
                return (((const struct lyd_node_any *)cur)->hints & 0x00800000u) != 0;
            }
        } else if (((const struct lyd_node_opaq *)cur)->format == LY_VALUE_JSON) {
            return 0;
        }
    }
    return 0;
}

static LY_ERR
cam_anydata_term_dup(const struct lyd_node *t1, const struct lyd_node *t2, ly_bool xml_anydata, ly_bool *dup)
{
    const struct ly_ctx *ctx = LYD_CTX(t1);
    const struct lysc_type *type = (t1->schema->nodetype == LYS_LEAFLIST) ?
            ((const struct lysc_node_leaflist *)t1->schema)->type :
            ((const struct lysc_node_leaf *)t1->schema)->type;
    struct lyd_value *v1 = &((struct lyd_node_term *)t1)->value;
    struct lyd_value *v2 = &((struct lyd_node_term *)t2)->value;
    const struct lyd_value *cur = v1;

    while (cur->realtype && (cur->realtype->basetype == LY_TYPE_UNION)) {
        cur = &cur->subvalue->value;
    }
    if (cam_keeps_type(type, v1) && cam_keeps_type(type, v2) &&
            (!cur->realtype || (cur->realtype->basetype != LY_TYPE_INST))) {
        *dup = 1;
        return LY_SUCCESS;
    }
    if (xml_anydata) {
        *dup = 0;
        return LY_SUCCESS;
    }
    return cam_same_readings(ctx, v1, v2, dup);
}

static LY_ERR
cam_anydata_entries_dup(const struct lyd_node *e1, const struct lyd_node *e2, ly_bool xml_anydata, ly_bool *dup)
{
    const struct lyd_node *k1, *k2;

    *dup = 0;
    if (lyd_compare_single(e1, e2, 0)) {
        return LY_SUCCESS;
    }
    if (e1->schema->nodetype == LYS_LEAFLIST) {
        return cam_anydata_term_dup(e1, e2, xml_anydata, dup);
    }
    *dup = 1;
    for (k1 = lyd_child(e1), k2 = lyd_child(e2);
            *dup && k1 && k2 && lysc_is_key(k1->schema) && lysc_is_key(k2->schema);
            k1 = k1->next, k2 = k2->next) {
        LY_CHECK_RET(cam_anydata_term_dup(k1, k2, xml_anydata, dup));
    }
    return LY_SUCCESS;
}

static LY_ERR
cam_validate_anydata_children_impl(const struct lyd_node *parent, const struct lyd_node *first,
        uint32_t val_opts, ly_bool check_meta)
{
    const struct ly_ctx *ctx;
    const struct lyd_node *child, *prev, *sib;
    const char *pmod = NULL;
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    LY_ERR rc = LY_SUCCESS;

    if (!first) {
        return LY_SUCCESS;
    }
    ctx = LYD_CTX(first);
    if (parent && parent->schema) {
        pmod = parent->schema->module->name;
        if (((parent->schema->nodetype & (LYS_CONTAINER | LYS_LIST)) ||
                (parent->schema->nodetype == LYS_ANYDATA)) && cam_node_has_printable_meta(parent)) {
            LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, parent, &seen, &seen_count, strdup("@")), cleanup);
        }
    } else if (parent && !parent->schema && (((const struct lyd_node_opaq *)parent)->format == LY_VALUE_JSON)) {
        pmod = ((const struct lyd_node_opaq *)parent)->name.module_name;
    }

    LY_LIST_FOR(first, child) {
        if (child->schema) {
            ly_bool first_of_schema = 1;

            for (prev = first; prev && (prev != child); prev = prev->next) {
                if (prev->schema == child->schema) {
                    first_of_schema = 0;
                    break;
                }
            }
            if (!first_of_schema) {
                if (!(child->schema->nodetype & (LYS_LEAFLIST | LYS_LIST))) {
                    if (!cam_in_xml_anydata(parent)) {
                        LOGVAL(ctx, child, LYVE_SYNTAX_JSON, "Duplicate JSON member \"%s\" in anydata.",
                                child->schema->name);
                        rc = LY_EVALID;
                        goto cleanup;
                    }
                } else if (!(val_opts & LYD_VALIDATE_OPERATIONAL) && !lysc_is_dup_inst_list(child->schema)) {
                    ly_bool xml_anydata = cam_in_xml_anydata(parent);

                    for (prev = first; prev && (prev != child); prev = prev->next) {
                        if (prev->schema == child->schema) {
                            ly_bool is_dup = 0;

                            LY_CHECK_GOTO(rc = cam_anydata_entries_dup(prev, child, xml_anydata, &is_dup), cleanup);
                            if (is_dup) {
                                LOGVAL(ctx, child, LYVE_DATA, "Duplicate instance of \"%s\" in anydata.",
                                        child->schema->name);
                                rc = LY_EVALID;
                                goto cleanup;
                            }
                        }
                    }
                }
            } else {
                char *eff = cam_anydata_eff_name(pmod, child);

                LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, child, &seen, &seen_count, eff), cleanup);
                if ((child->schema->nodetype & (LYS_LEAF | LYS_LEAFLIST)) ||
                        (child->schema->nodetype == LYS_ANYXML)) {
                    ly_bool has_meta = 0;

                    LY_LIST_FOR(first, sib) {
                        if ((sib->schema == child->schema) && cam_node_has_printable_meta(sib)) {
                            has_meta = 1;
                            break;
                        }
                    }
                    if (has_meta) {
                        char *meff = NULL;
                        char *base = cam_anydata_eff_name(pmod, child);

                        if (base) {
                            if (asprintf(&meff, "@%s", base) == -1) {
                                meff = NULL;
                            }
                            free(base);
                        }
                        LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, child, &seen, &seen_count, meff), cleanup);
                    }
                }
            }
            if (child->schema->nodetype != LYS_ANYXML) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_children_impl(child, lyd_child_any(child), val_opts,
                        check_meta), cleanup);
            }
        } else {
            const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)child;
            ly_bool same_prev = 0;

            LY_CHECK_GOTO(rc = cam_validate_anydata_one(child, val_opts, check_meta), cleanup);

            if (opaq->format == LY_VALUE_JSON) {
                uint32_t hints = opaq->hints & 0x0000FFFFu;

                for (prev = first; prev && (prev != child); prev = prev->next) {
                    if (!prev->schema && cam_same_opaque(prev, child, 0)) {
                        const struct lyd_node_opaq *popaq = (const struct lyd_node_opaq *)prev;
                        uint32_t phints = popaq->hints & 0x0000FFFFu;

                        if (!(opaq->hints & 0x00080000u) && !(popaq->hints & 0x00080000u) &&
                                (((hints & LYD_NODEHINT_LIST) && (phints & LYD_NODEHINT_LIST)) ||
                                ((hints & LYD_NODEHINT_LEAFLIST) && (phints & LYD_NODEHINT_LEAFLIST)))) {
                            same_prev = 1;
                            break;
                        }
                    }
                }
                if (!same_prev) {
                    LY_CHECK_GOTO(rc = cam_anydata_seen_add(ctx, child, &seen, &seen_count,
                            cam_anydata_eff_name(pmod, child)), cleanup);
                }

                if (!(val_opts & LYD_VALIDATE_OPERATIONAL) && opaq->name.name && (opaq->name.name[0] != '@') &&
                        !(opaq->hints & (0x00080000u | LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER)) &&
                        (opaq->hints & LYD_NODEHINT_LEAFLIST) && !opaq->child) {
                    for (prev = first; prev && (prev != child); prev = prev->next) {
                        const struct lyd_node_opaq *popaq;

                        if (prev->schema) {
                            continue;
                        }
                        popaq = (const struct lyd_node_opaq *)prev;
                        if ((popaq->format == LY_VALUE_JSON) &&
                                !(popaq->hints & (0x00080000u | LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER)) &&
                                (popaq->hints & LYD_NODEHINT_LEAFLIST) && !popaq->child &&
                                cam_same_opaque(prev, child, 0)) {
                            ly_bool is_dup = !lyd_compare_single(prev, child, 0);

                            if (!is_dup && (cam_opaq_json_kind(popaq) == cam_opaq_json_kind(opaq)) &&
                                    ((cam_opaq_json_kind(opaq) & 0xFFu) == 6u)) {
                                const char *v1 = popaq->value ? popaq->value : "";
                                const char *v2 = opaq->value ? opaq->value : "";

                                is_dup = cam_json_num_equal(v1, strlen(v1), v2, strlen(v2));
                            }
                            if (is_dup) {
                                LOGVAL(ctx, child, LYVE_DATA, "Duplicate leaf-list value \"%s\" in anydata.",
                                        opaq->value ? opaq->value : "");
                                rc = LY_EVALID;
                                goto cleanup;
                            }
                        }
                    }
                }
            }
        }
    }

    if (check_meta) {
        LY_LIST_FOR(first, child) {
            const struct lyd_node_opaq *opaq;
            const char *raw;
            char *eff_meta, *tname;
            ly_bool found_target = 0, is_arr = 0;
            uint32_t target_len = 0;

            if (child->schema) {
                continue;
            }
            opaq = (const struct lyd_node_opaq *)child;
            if ((opaq->format != LY_VALUE_JSON) || !opaq->name.name || (opaq->name.name[0] != '@')) {
                continue;
            }
            raw = opaq->name.name;
            if (!raw[1]) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_meta_opaq_obj(ctx, opaq, 0), cleanup);
                continue;
            }
            if (!(opaq->hints & (0x00080000u | 0x00200000u)) &&
                    (opaq->hints & (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST))) {
                ly_bool seen_prev_meta = 0;

                for (prev = first; prev && (prev != child); prev = prev->next) {
                    if (!prev->schema && cam_same_opaque(prev, child, 0)) {
                        seen_prev_meta = 1;
                        break;
                    }
                }
                if (seen_prev_meta) {
                    continue;
                }
            }
            eff_meta = cam_anydata_eff_name(pmod, child);
            if (!eff_meta) {
                LOGMEM(ctx);
                rc = LY_EMEM;
                goto cleanup;
            }
            tname = eff_meta + 1;

            LY_LIST_FOR(first, sib) {
                char *sname;

                if (sib == child) {
                    continue;
                }
                if (!sib->schema) {
                    const struct lyd_node_opaq *so = (const struct lyd_node_opaq *)sib;

                    if ((so->format == LY_VALUE_JSON) && so->name.name && (so->name.name[0] == '@')) {
                        continue;
                    }
                }
                sname = cam_anydata_eff_name(pmod, sib);
                if (!sname) {
                    free(eff_meta);
                    LOGMEM(ctx);
                    rc = LY_EMEM;
                    goto cleanup;
                }
                if (strcmp(sname, tname)) {
                    free(sname);
                    continue;
                }
                free(sname);
                found_target = 1;
                if (sib->schema) {
                    if (sib->schema->nodetype == LYS_LEAFLIST) {
                        is_arr = 1;
                        target_len++;
                    } else if (!(sib->schema->nodetype & (LYS_LEAF | LYS_ANYXML))) {
                        LOGVAL(ctx, child, LYVE_SYNTAX_JSON,
                                "Metadata \"%s\" cannot reference a non-leaf node in anydata.", raw);
                        free(eff_meta);
                        rc = LY_EVALID;
                        goto cleanup;
                    }
                } else {
                    const struct lyd_node_opaq *so = (const struct lyd_node_opaq *)sib;

                    if (so->hints & 0x00080000u) {
                        ly_bool single_empty = 0, obj_arr = 0;
                        uint32_t arr_len = 0;

                        if (cam_inspect_anydata_raw_array(ctx, so->value, &single_empty, &obj_arr, &arr_len) ||
                                obj_arr) {
                            LOGVAL(ctx, child, LYVE_SYNTAX_JSON,
                                    "Metadata \"%s\" cannot reference a list node in anydata.", raw);
                            free(eff_meta);
                            rc = LY_EVALID;
                            goto cleanup;
                        }
                        if (!single_empty) {
                            is_arr = 1;
                            target_len = arr_len;
                        }
                    } else if ((so->hints & LYD_NODEHINT_LEAFLIST) && !(so->hints & LYD_NODEHINT_LIST)) {
                        is_arr = 1;
                        target_len++;
                    } else if (so->child || (so->hints & (LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST))) {
                        LOGVAL(ctx, child, LYVE_SYNTAX_JSON,
                                "Metadata \"%s\" cannot reference a container or list node in anydata.", raw);
                        free(eff_meta);
                        rc = LY_EVALID;
                        goto cleanup;
                    }
                }
            }
            free(eff_meta);

            if (!found_target) {
                LOGVAL(ctx, child, LYVE_REFERENCE,
                        "Missing JSON data instance to be coupled with \"%s\" metadata in anydata.", raw);
                rc = LY_EVALID;
                goto cleanup;
            }
            if (!is_arr) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_meta_opaq_obj(ctx, opaq, 0), cleanup);
            } else if (opaq->hints & 0x00200000u) {
                /* empty metadata array [] */
            } else if (opaq->hints & 0x00080000u) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_raw_meta_arr(ctx, child, opaq->value, target_len), cleanup);
            } else if (opaq->hints & (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST)) {
                const struct lyd_node *elem;
                uint32_t mcount = 0;

                for (elem = child; elem; elem = elem->next) {
                    const struct lyd_node_opaq *eo;
                    ly_bool is_null_elem;

                    if (elem->schema || !cam_same_opaque(elem, child, 0)) {
                        continue;
                    }
                    eo = (const struct lyd_node_opaq *)elem;
                    if (++mcount > target_len) {
                        LOGVAL(ctx, elem, LYVE_REFERENCE,
                                "Metadata array \"%s\" has more elements than its leaf-list in anydata.", raw);
                        rc = LY_EVALID;
                        goto cleanup;
                    }
                    is_null_elem = !eo->child &&
                            ((eo->hints & 0x00040000u) ||
                            (!(eo->hints & (LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST |
                                    LYD_VALHINT_STRING | LYD_VALHINT_DECNUM | LYD_VALHINT_BOOLEAN)) &&
                            (!eo->value || !eo->value[0])));
                    if (!is_null_elem) {
                        LY_CHECK_GOTO(rc = cam_validate_anydata_meta_opaq_obj(ctx, eo, 1), cleanup);
                    }
                }
            } else {
                LOGVAL(ctx, child, LYVE_SYNTAX_JSON,
                        "Metadata for leaf-list \"%s\" must be a JSON array in anydata.", raw);
                rc = LY_EVALID;
                goto cleanup;
            }
        }
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return rc;
}

LY_ERR
cam_validate_anydata_children(const struct lyd_node *parent, const struct lyd_node *first, uint32_t val_opts)
{
    return cam_validate_anydata_children_impl(parent, first, val_opts, 1);
}

static LY_ERR
cam_check_anyxml_detach_node(const struct lyd_node *parent)
{
    const struct ly_ctx *ctx;
    const struct lyd_node *child, *prev;
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    LY_ERR rc = LY_SUCCESS;

    if (!parent || !parent->schema || (parent->schema->nodetype == LYS_ANYXML)) {
        return LY_SUCCESS;
    }
    ctx = LYD_CTX(parent);

    if (((parent->schema->nodetype & (LYS_CONTAINER | LYS_LIST)) || (parent->schema->nodetype == LYS_ANYDATA)) &&
            cam_node_has_printable_meta(parent)) {
        LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, parent, &seen, &seen_count, strdup("@")), cleanup);
    }

    LY_LIST_FOR(lyd_child_any(parent), child) {
        if (cam_will_strip_empty_anyxml_opaq(parent, child)) {
            continue;
        }
        if (child->schema) {
            ly_bool first_of_schema = 1;

            for (prev = lyd_child_any(parent); prev && (prev != child); prev = prev->next) {
                if (prev->schema == child->schema) {
                    first_of_schema = 0;
                    break;
                }
            }
            if (first_of_schema) {
                char *dname = NULL;

                if (child->schema->module == parent->schema->module) {
                    dname = strdup(child->schema->name);
                } else if (asprintf(&dname, "%s:%s", child->schema->module->name, child->schema->name) == -1) {
                    dname = NULL;
                }
                LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, dname), cleanup);

                if ((child->schema->nodetype & (LYS_LEAF | LYS_LEAFLIST)) ||
                        (child->schema->nodetype == LYS_ANYXML)) {
                    char *mname = NULL;

                    if (child->schema->module == parent->schema->module) {
                        if (asprintf(&mname, "@%s", child->schema->name) == -1) {
                            mname = NULL;
                        }
                    } else {
                        if (asprintf(&mname, "@%s:%s", child->schema->module->name, child->schema->name) == -1) {
                            mname = NULL;
                        }
                    }
                    LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, mname), cleanup);
                }
            }
            LY_CHECK_GOTO(rc = cam_check_anyxml_detach_node(child), cleanup);
        } else {
            const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)child;
            uint32_t hints = cam_detach_opaq_hints(parent, opaq);
            const char *module_name = NULL;
            const char *pmod = parent->schema->module->name;
            size_t pmod_len = strlen(pmod);
            ly_bool same_prev = 0, prev_has_attr = 0;
            char *oname = NULL;

            if (parent->schema->nodetype == LYS_ANYDATA) {
                LY_CHECK_GOTO(rc = cam_validate_anydata_one(child, LYD_VALIDATE_OPERATIONAL, 0), cleanup);
            }

            for (prev = lyd_child_any(parent); prev && (prev != child); prev = prev->next) {
                if (!prev->schema && !cam_will_strip_empty_anyxml_opaq(parent, prev) &&
                        cam_same_opaque(prev, child, 0)) {
                    const struct lyd_node_opaq *popaq = (const struct lyd_node_opaq *)prev;
                    uint32_t phints = cam_detach_opaq_hints(parent, popaq);

                    if (((hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) &&
                            (phints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) ||
                            ((opaq->format == LY_VALUE_XML) && (popaq->format == LY_VALUE_XML))) {
                        same_prev = 1;
                        if (popaq->attr) {
                            prev_has_attr = 1;
                        }
                    }
                }
            }

            if (opaq->format == LY_VALUE_JSON) {
                module_name = opaq->name.module_name;
            } else if ((opaq->format == LY_VALUE_XML) && opaq->name.module_ns) {
                const struct lys_module *mod = ly_ctx_get_module_implemented_ns(ctx, opaq->name.module_ns);
                if (mod) {
                    module_name = mod->name;
                }
            }

            if (!same_prev) {
                if (module_name && strcmp(pmod, module_name)) {
                    if (asprintf(&oname, "%s:%s", module_name, opaq->name.name) == -1) {
                        oname = NULL;
                    }
                } else if (!module_name && (opaq->format == LY_VALUE_JSON) &&
                        (parent->schema->nodetype == LYS_ANYDATA) && opaq->name.name) {
                    const char *raw = opaq->name.name;

                    if ((raw[0] == '@') && !strncmp(raw + 1, pmod, pmod_len) && (raw[1 + pmod_len] == ':') &&
                            cam_is_yang_ident(raw + 1 + pmod_len + 1)) {
                        if (asprintf(&oname, "@%s", raw + 1 + pmod_len + 1) == -1) {
                            oname = NULL;
                        }
                    } else if ((raw[0] != '@') && !strncmp(raw, pmod, pmod_len) && (raw[pmod_len] == ':') &&
                            cam_is_yang_ident(raw + pmod_len + 1)) {
                        oname = strdup(raw + pmod_len + 1);
                    } else {
                        oname = strdup(raw);
                    }
                } else {
                    oname = strdup(opaq->name.name ? opaq->name.name : "");
                }
                LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, oname), cleanup);
            }

            if (opaq->attr && !prev_has_attr && !opaq->child &&
                    !(hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER))) {
                char *mname = NULL;

                if (module_name && strcmp(pmod, module_name)) {
                    if (asprintf(&mname, "@%s:%s", module_name, opaq->name.name) == -1) {
                        mname = NULL;
                    }
                } else {
                    if (asprintf(&mname, "@%s", opaq->name.name ? opaq->name.name : "") == -1) {
                        mname = NULL;
                    }
                }
                LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, mname), cleanup);
            }
        }
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return rc;
}

LY_ERR
cam_check_unlink_tree(const struct lyd_node *node)
{
    if (!node || !cam_tree_in_anyxml(lyd_parent(node))) {
        return LY_SUCCESS;
    }
    return cam_check_anyxml_detach_node(node);
}

LY_ERR
cam_check_insert_into_anyxml(const struct lyd_node *node)
{
    const struct ly_ctx *ctx;
    const struct lyd_node *child, *prev, *sib;
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    LY_ERR rc = LY_SUCCESS;

    if (!node || !node->schema || (node->schema->nodetype == LYS_ANYXML)) {
        return LY_SUCCESS;
    }
    ctx = LYD_CTX(node);

    if (((node->schema->nodetype & (LYS_CONTAINER | LYS_LIST)) || (node->schema->nodetype == LYS_ANYDATA)) &&
            cam_node_has_printable_meta(node)) {
        LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, node, &seen, &seen_count, strdup("@")), cleanup);
    }

    LY_LIST_FOR(lyd_child_any(node), child) {
        if (child->schema) {
            ly_bool first_of_schema = 1;

            for (prev = lyd_child_any(node); prev && (prev != child); prev = prev->next) {
                if (prev->schema == child->schema) {
                    first_of_schema = 0;
                    break;
                }
            }
            if (first_of_schema) {
                ly_bool need_prefix = (node->schema->nodetype == LYS_ANYDATA) ||
                        (child->schema->module != node->schema->module);
                char *dname = NULL;

                if (need_prefix) {
                    if (asprintf(&dname, "%s:%s", child->schema->module->name, child->schema->name) == -1) {
                        dname = NULL;
                    }
                } else {
                    dname = strdup(child->schema->name);
                }
                LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, dname), cleanup);

                if ((child->schema->nodetype & (LYS_LEAF | LYS_LEAFLIST)) ||
                        (child->schema->nodetype == LYS_ANYXML)) {
                    ly_bool has_meta = 0;

                    LY_LIST_FOR(lyd_child_any(node), sib) {
                        if ((sib->schema == child->schema) && cam_node_has_printable_meta(sib)) {
                            has_meta = 1;
                            break;
                        }
                    }
                    if (has_meta) {
                        char *mname = NULL;

                        if (need_prefix) {
                            if (asprintf(&mname, "@%s:%s", child->schema->module->name, child->schema->name) == -1) {
                                mname = NULL;
                            }
                        } else {
                            if (asprintf(&mname, "@%s", child->schema->name) == -1) {
                                mname = NULL;
                            }
                        }
                        LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, mname), cleanup);
                    }
                }
            }
            LY_CHECK_GOTO(rc = cam_check_insert_into_anyxml(child), cleanup);
        } else {
            const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)child;
            uint32_t hints = cam_detach_opaq_hints(node, opaq);
            const char *module_name = NULL;
            ly_bool same_prev = 0, prev_has_attr = 0, will_prefix;
            char *oname = NULL;

            for (prev = lyd_child_any(node); prev && (prev != child); prev = prev->next) {
                if (!prev->schema && cam_same_opaque(prev, child, 0)) {
                    const struct lyd_node_opaq *popaq = (const struct lyd_node_opaq *)prev;
                    uint32_t phints = cam_detach_opaq_hints(node, popaq);

                    if (((hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) &&
                            (phints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) ||
                            ((opaq->format == LY_VALUE_XML) && (popaq->format == LY_VALUE_XML))) {
                        same_prev = 1;
                        if (popaq->attr) {
                            prev_has_attr = 1;
                        }
                    }
                }
            }

            if (opaq->format == LY_VALUE_JSON) {
                module_name = opaq->name.module_name;
            } else if ((opaq->format == LY_VALUE_XML) && opaq->name.module_ns) {
                const struct lys_module *mod = ly_ctx_get_module_implemented_ns(ctx, opaq->name.module_ns);
                if (mod) {
                    module_name = mod->name;
                }
            }
            will_prefix = module_name &&
                    (((opaq->format == LY_VALUE_JSON) && (node->schema->nodetype == LYS_ANYDATA)) ||
                    strcmp(node->schema->module->name, module_name));

            if (!same_prev) {
                if (will_prefix) {
                    if (asprintf(&oname, "%s:%s", module_name, opaq->name.name) == -1) {
                        oname = NULL;
                    }
                } else if (!module_name && (opaq->format == LY_VALUE_JSON) &&
                        (node->schema->nodetype == LYS_ANYDATA) && (opaq->hints & 0x00400000u) &&
                        opaq->name.name && (opaq->name.name[0] == '@') && opaq->name.name[1]) {
                    if (asprintf(&oname, "@%s:%s", node->schema->module->name, opaq->name.name + 1) == -1) {
                        oname = NULL;
                    }
                } else {
                    oname = strdup(opaq->name.name ? opaq->name.name : "");
                }
                LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, oname), cleanup);
            }

            if (opaq->attr && !prev_has_attr && !opaq->child &&
                    !(hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER))) {
                char *mname = NULL;

                if (will_prefix) {
                    if (asprintf(&mname, "@%s:%s", module_name, opaq->name.name) == -1) {
                        mname = NULL;
                    }
                } else {
                    if (asprintf(&mname, "@%s", opaq->name.name ? opaq->name.name : "") == -1) {
                        mname = NULL;
                    }
                }
                LY_CHECK_GOTO(rc = cam_detach_seen_add(ctx, child, &seen, &seen_count, mname), cleanup);
            }
        }
    }

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return rc;
}

static void
cam_normalize_detached_opaq_name(const struct lyd_node *parent, struct lyd_node *child)
{
    struct lyd_node_opaq *opaq;
    const struct ly_ctx *ctx;
    const char *raw, *pmod, *colon, *new_name = NULL, *new_mod = NULL, *new_pref = NULL;
    size_t pmod_len, pref_len;

    if (!parent || !parent->schema || (parent->schema->nodetype == LYS_ANYXML) || !child || child->schema) {
        return;
    }
    opaq = (struct lyd_node_opaq *)child;
    if ((opaq->format != LY_VALUE_JSON) || opaq->name.module_name || !opaq->name.name || !opaq->name.name[0]) {
        return;
    }
    ctx = LYD_CTX(parent);
    raw = opaq->name.name;
    pmod = parent->schema->module->name;
    pmod_len = strlen(pmod);

    if (raw[0] == '@') {
        if ((parent->schema->nodetype == LYS_ANYDATA) && !strncmp(raw + 1, pmod, pmod_len) &&
                (raw[1 + pmod_len] == ':') && cam_is_yang_ident(raw + 1 + pmod_len + 1)) {
            char *buf = NULL;

            if (asprintf(&buf, "@%s", raw + 1 + pmod_len + 1) != -1) {
                if (!lydict_insert_zc(ctx, buf, &new_name)) {
                    lydict_remove(ctx, opaq->name.name);
                    opaq->name.name = new_name;
                    opaq->hints |= 0x00400000u;
                }
            }
        }
        return;
    }

    colon = strchr(raw, ':');
    if (colon) {
        pref_len = (size_t)(colon - raw);
        if (!cam_is_yang_ident_len(raw, pref_len) || !cam_is_yang_ident(colon + 1)) {
            return;
        }
        if ((pref_len == pmod_len) && !strncmp(raw, pmod, pmod_len)) {
            if (parent->schema->nodetype == LYS_ANYDATA) {
                if (!lydict_insert(ctx, raw, pref_len, &new_pref)) {
                    if (!lydict_insert(ctx, raw, pref_len, &new_mod)) {
                        if (!lydict_insert(ctx, colon + 1, 0, &new_name)) {
                            lydict_remove(ctx, opaq->name.name);
                            lydict_remove(ctx, opaq->name.prefix);
                            opaq->name.prefix = new_pref;
                            opaq->name.module_name = new_mod;
                            opaq->name.name = new_name;
                            return;
                        }
                        lydict_remove(ctx, new_mod);
                    }
                    lydict_remove(ctx, new_pref);
                }
            }
            return;
        }
        if (!lydict_insert(ctx, raw, pref_len, &new_pref)) {
            if (!lydict_insert(ctx, raw, pref_len, &new_mod)) {
                if (!lydict_insert(ctx, colon + 1, 0, &new_name)) {
                    lydict_remove(ctx, opaq->name.name);
                    lydict_remove(ctx, opaq->name.prefix);
                    opaq->name.prefix = new_pref;
                    opaq->name.module_name = new_mod;
                    opaq->name.name = new_name;
                    return;
                }
                lydict_remove(ctx, new_mod);
            }
            lydict_remove(ctx, new_pref);
        }
        return;
    }

    if ((parent->schema->nodetype != LYS_ANYDATA) && cam_is_yang_ident(raw)) {
        if (!lydict_insert(ctx, pmod, pmod_len, &new_mod)) {
            opaq->name.module_name = new_mod;
        }
    }
}

void
cam_canonicalize_into_anyxml(struct lyd_node *node)
{
    struct lyd_node *child;

    if (!node || !node->schema || (node->schema->nodetype == LYS_ANYXML)) {
        return;
    }
    LY_LIST_FOR(lyd_child_any(node), child) {
        if (!child->schema) {
            if (node->schema->nodetype == LYS_ANYDATA) {
                struct lyd_node_opaq *opaq = (struct lyd_node_opaq *)child;

                if ((opaq->format == LY_VALUE_JSON) && !opaq->name.module_name &&
                        (opaq->hints & 0x00400000u) && opaq->name.name &&
                        (opaq->name.name[0] == '@') && opaq->name.name[1]) {
                    char *buf = NULL;
                    const char *new_name = NULL;

                    if (asprintf(&buf, "@%s:%s", node->schema->module->name, opaq->name.name + 1) != -1) {
                        if (!lydict_insert_zc(LYD_CTX(node), buf, &new_name)) {
                            lydict_remove(LYD_CTX(node), opaq->name.name);
                            opaq->name.name = new_name;
                            opaq->hints &= ~0x00400000u;
                        }
                    }
                }
            }
        } else if (child->schema->nodetype != LYS_ANYXML) {
            cam_canonicalize_into_anyxml(child);
        }
    }
}

static void
cam_canonicalize_from_anyxml(struct lyd_node *node)
{
    struct lyd_node *child, *next, *detached_head = NULL, *detached_tail = NULL;
    uint32_t saved_flags;

    if (!node) {
        return;
    }
    cam_strip_anyxml_raw_meta(node);
    if (!node->schema || (node->schema->nodetype == LYS_ANYXML)) {
        return;
    }

    LY_LIST_FOR_SAFE(lyd_child_any(node), next, child) {
        if (cam_is_empty_json_array_opaq(child)) {
            const struct lysc_node *snode = cam_anyxml_opaq_snode(child);
            if (snode && (snode->nodetype & (LYS_LEAFLIST | LYS_LIST))) {
                if (snode->nodetype == LYS_LEAFLIST) {
                    const char *cname = LYD_NAME(child);
                    struct lyd_node *sib, *sib_next;

                    LY_LIST_FOR_SAFE(lyd_child_any(node), sib_next, sib) {
                        if ((sib != child) && cam_is_empty_json_array_opaq(sib) &&
                                (LYD_NAME(sib)[0] == '@') && !strcmp(LYD_NAME(sib) + 1, cname)) {
                            if (sib == next) {
                                next = sib->next;
                            }
                            lyd_free_tree(sib);
                        }
                    }
                }
                lyd_free_tree(child);
                continue;
            }
        }
        if (!child->schema) {
            cam_normalize_detached_opaq_name(node, child);
        }
        cam_canonicalize_from_anyxml(child);
    }

    if (!(node->schema->nodetype & (LYS_CONTAINER | LYS_LIST | LYS_RPC | LYS_ACTION | LYS_NOTIF | LYS_ANYDATA))) {
        return;
    }

    saved_flags = node->flags;
    LY_LIST_FOR_SAFE(lyd_child_any(node), next, child) {
        if (child->schema && lysc_is_key(child->schema)) {
            continue;
        }
        lyd_unlink(child);
        if (!detached_head) {
            detached_head = detached_tail = child;
        } else {
            detached_tail->next = child;
            child->prev = detached_tail;
            detached_head->prev = child;
            detached_tail = child;
        }
    }
    LY_LIST_FOR_SAFE(detached_head, next, child) {
        child->next = NULL;
        child->prev = child;
        lyd_insert_node(node, NULL, child, LYD_INSERT_NODE_DEFAULT);
    }
    node->flags = saved_flags;
}

LIBYANG_API_DEF LY_ERR
lyd_unlink_tree(struct lyd_node *node)
{
    ly_bool cam_was_anyxml;

    LY_CHECK_RET(lyd_unlink_check(node));
    cam_was_anyxml = cam_tree_in_anyxml(lyd_parent(node));
    lyd_unlink(node);
    if (cam_was_anyxml) {
        cam_canonicalize_from_anyxml(node);
    }

    return LY_SUCCESS;
}
]=])
replace_once([=[
        } else if ((match_trg->schema->nodetype & LYS_ANYDATA) && lyd_compare_single(sibling_src, match_trg, 0)) {
            /* update value */
            any = (const struct lyd_node_any *)sibling_src;
            LY_CHECK_RET(lyd_any_copy_value(match_trg, any->child, any->value, any->hints));
]=] [=[
        } else if ((match_trg->schema->nodetype & LYS_ANYDATA) && lyd_compare_single(sibling_src, match_trg, 0)) {
            struct lyd_node *cam_old_child = ((struct lyd_node_any *)match_trg)->child, *cam_iter;
            LY_ERR cam_rc;

            ((struct lyd_node_any *)match_trg)->child = NULL;
            LY_LIST_FOR(cam_old_child, cam_iter) {
                cam_iter->parent = NULL;
            }

            /* update value */
            any = (const struct lyd_node_any *)sibling_src;
            cam_rc = lyd_any_copy_value(match_trg, any->child, any->value, any->hints);
            if (cam_rc) {
                ((struct lyd_node_any *)match_trg)->child = cam_old_child;
                LY_LIST_FOR(cam_old_child, cam_iter) {
                    cam_iter->parent = match_trg;
                }
                return cam_rc;
            }
            if (cam_old_child && ((struct lyd_node_any *)match_trg)->child) {
                cam_rc = cam_reconcile_any_annotations(((struct lyd_node_any *)match_trg)->child, cam_old_child);
                if (cam_rc) {
                    lyd_free_siblings(((struct lyd_node_any *)match_trg)->child);
                    ((struct lyd_node_any *)match_trg)->child = cam_old_child;
                    LY_LIST_FOR(cam_old_child, cam_iter) {
                        cam_iter->parent = match_trg;
                    }
                    return cam_rc;
                }
            }
            lyd_free_siblings(cam_old_child);
]=])
# Keep internal yang:cam_ll_meta_len on the first sibling instance of a leaf-list across moves,
# inserts before the first instance, removes, and unlinks.
replace_once([=[
void
lyd_insert_before_node(struct lyd_node *sibling, struct lyd_node *node)
{
    assert(!node->next && (node->prev == node) && (sibling != node));

    node->next = sibling;
    /* covers situation of sibling being first */
    node->prev = sibling->prev;
    sibling->prev = node;
    if (node->prev->next) {
        /* sibling had a preceding node */
        node->prev->next = node;
    } else if (sibling->parent) {
        /* sibling was first and we must also change parent child pointer */
        ((struct lyd_node_inner *)sibling->parent)->child = node;
    }
    node->parent = sibling->parent;

    if (!(node->flags & LYD_DEFAULT)) {
        /* remove default flags from NP containers */
        lyd_np_cont_dflt_del(node->parent);
    }
}
]=] [=[
static void
cam_move_ll_meta_len(struct lyd_node *from, struct lyd_node *to)
{
    struct lyd_meta **mp, *m, *tm;
    ly_bool to_has = 0;

    if (!from || !to || !from->schema || (from->schema != to->schema) || (from->schema->nodetype != LYS_LEAFLIST)) {
        return;
    }
    for (tm = to->meta; tm; tm = tm->next) {
        if (!strcmp(tm->annotation->module->name, "yang") && !strcmp(tm->name, "cam_ll_meta_len")) {
            to_has = 1;
            break;
        }
    }
    for (mp = &from->meta; (m = *mp); mp = &m->next) {
        if (!strcmp(m->annotation->module->name, "yang") && !strcmp(m->name, "cam_ll_meta_len")) {
            *mp = m->next;
            m->next = NULL;
            m->parent = NULL;
            if (to_has) {
                lyd_free_meta_single(m);
            } else {
                lyd_insert_meta(to, m, 0);
            }
            return;
        }
    }
}

void
lyd_insert_before_node(struct lyd_node *sibling, struct lyd_node *node)
{
    assert(!node->next && (node->prev == node) && (sibling != node));

    node->next = sibling;
    /* covers situation of sibling being first */
    node->prev = sibling->prev;
    sibling->prev = node;
    if (node->prev->next) {
        /* sibling had a preceding node */
        node->prev->next = node;
    } else if (sibling->parent) {
        /* sibling was first and we must also change parent child pointer */
        ((struct lyd_node_inner *)sibling->parent)->child = node;
    }
    node->parent = sibling->parent;

    if (!(node->flags & LYD_DEFAULT) && node->schema && (node->schema == sibling->schema) &&
            (node->schema->nodetype == LYS_LEAFLIST) &&
            (!node->prev->next || (node->prev->schema != node->schema))) {
        cam_move_ll_meta_len(sibling, node);
    }

    if (!(node->flags & LYD_DEFAULT)) {
        /* remove default flags from NP containers */
        lyd_np_cont_dflt_del(node->parent);
    }
}
]=])
replace_once([=[
void
lyd_unlink_ignore_lyds(struct lyd_node **first_sibling_p, struct lyd_node *node)
{
    struct lyd_node *first_sibling;

    /* update hashes while still linked into the tree */
    lyd_unlink_hash(node);
]=] [=[
void
lyd_unlink_ignore_lyds(struct lyd_node **first_sibling_p, struct lyd_node *node)
{
    struct lyd_node *first_sibling;

    if (node->schema && (node->schema->nodetype == LYS_LEAFLIST) &&
            (!node->prev->next || (node->prev->schema != node->schema)) &&
            node->next && (node->next->schema == node->schema)) {
        cam_move_ll_meta_len(node, node->next);
    }

    /* update hashes while still linked into the tree */
    lyd_unlink_hash(node);
]=])
file(WRITE "${parser}" "${source}")

# The text of a value is not enough to give it another type of a union.
set(diff "${directory}/diff.c")
file(SHA256 "${diff}" digest)
if(NOT digest STREQUAL "56a9cf5a05341b078afab39ad701fe866ab3063b438ab1b52bc4bee65cad5e18")
    message(FATAL_ERROR "Review the libyang diff union replace workaround for this version")
endif()
file(READ "${diff}" source)
replace_once("                r = lyd_change_term(match, lyd_get_value(diff_node));"
             "                r = lyd_change_term_val(match, &((struct lyd_node_term *)diff_node)->value, 0, 0);")
file(WRITE "${diff}" "${source}")

# The size of a leafref value in LYB comes from its target. Without one, the
# value of an annotation cannot be read, not even to skip it.
set(lyb "${directory}/parser_lyb.c")
file(SHA256 "${lyb}" digest)
if(NOT digest STREQUAL "8c114ab8fdf7a2e548dcda9694e87026965b536daa878a5c1696c7def2be24e9")
    message(FATAL_ERROR "Review the libyang LYB leafref annotation workaround for this version")
endif()
file(READ "${lyb}" source)
replace_once([=[
        /* meta value */
        rc = lyb_read_value(ant_type, &value, &value_size_bits, lybctx->parse_ctx);
]=] [=[
        if ((ant_type->basetype == LY_TYPE_LEAFREF) && !((const struct lysc_type_leafref *)ant_type)->realtype) {
            LOGVAL(lybctx->parse_ctx->ctx, NULL, LYVE_DATA, "An annotation with a leafref type is not supported.");
            rc = LY_EVALID;
            goto cleanup;
        }

        /* meta value */
        rc = lyb_read_value(ant_type, &value, &value_size_bits, lybctx->parse_ctx);
]=])
# Preserve opaque and anyxml/anydata hints across same-build LYB round-trips.
replace_once([=[
    /* parse format */
    lyb_read(&byte, LYB_OPAQ_FORMAT_BITS, lybctx->parse_ctx);
    if (byte == LYB_OPAQ_FORMAT_XML) {
        format = LY_VALUE_XML;
    } else {
        assert(byte == LYB_OPAQ_FORMAT_JSON);
        format = LY_VALUE_JSON;
    }

    /* parse value prefixes */
    ret = lyb_parse_prefix_data(lybctx->parse_ctx, format, &val_prefix_data);
    LY_CHECK_GOTO(ret, cleanup);

    /* create node */
    ret = lyd_create_opaq(ctx, name, strlen(name), prefix, ly_strlen(prefix), module_key, ly_strlen(module_key),
            value, strlen(value), &dynamic, format, val_prefix_data, LYD_HINT_DATA, &node);
]=] [=[
    uint32_t cam_hints = 0;

    /* parse format */
    lyb_read(&byte, LYB_OPAQ_FORMAT_BITS, lybctx->parse_ctx);
    if (byte == LYB_OPAQ_FORMAT_XML) {
        format = LY_VALUE_XML;
    } else {
        assert(byte == LYB_OPAQ_FORMAT_JSON);
        format = LY_VALUE_JSON;
    }
    lyb_read(&cam_hints, sizeof cam_hints * 8, lybctx->parse_ctx);
    cam_hints = le32toh(cam_hints);

    /* parse value prefixes */
    ret = lyb_parse_prefix_data(lybctx->parse_ctx, format, &val_prefix_data);
    LY_CHECK_GOTO(ret, cleanup);

    /* create node */
    ret = lyd_create_opaq(ctx, name, strlen(name), prefix, ly_strlen(prefix), module_key, ly_strlen(module_key),
            value, strlen(value), &dynamic, format, val_prefix_data, cam_hints, &node);
]=])
replace_once([=[
    /* read necessary basic data */
    rc = lyb_parse_node_header(lybctx, snode, UINT32_MAX, &flags, &meta);
    LY_CHECK_GOTO(rc, cleanup);

    /* parse value type */
    lyb_read_count((uint32_t *)&value_type, lybctx->parse_ctx);

    /* create the node */
    if (value_type == 0) {
        /* backup original options and use specific ones */
        prev_parse_opts = lybctx->parse_opts;
        prev_int_opts = lybctx->int_opts;
        lybctx->parse_opts = LYD_PARSE_ONLY | LYD_PARSE_OPAQ;
        lybctx->int_opts = LYD_INTOPT_ANY | LYD_INTOPT_WITH_SIBLINGS;

        /* parse LYB siblings, restore options */
        rc = lyb_parse_siblings(lybctx, NULL, 0, &tree, NULL);
        lybctx->parse_opts = prev_parse_opts;
        lybctx->int_opts = prev_int_opts;
        LY_CHECK_GOTO(rc, cleanup);

        /* use the data tree value */
        rc = lyd_create_any(snode, tree, NULL, 0, 1, 0, &node);
        LY_CHECK_GOTO(rc, cleanup);
        tree = NULL;
    } else if (value_type == 1) {
        /* string value */
        rc = lyb_read_string(&value, lybctx->parse_ctx);
        LY_CHECK_GOTO(rc, cleanup);

        /* use the string value */
        rc = lyd_create_any(snode, NULL, value, 0, 1, 0, &node);
]=] [=[
    uint32_t cam_hints = 0;

    /* read necessary basic data */
    rc = lyb_parse_node_header(lybctx, snode, UINT32_MAX, &flags, &meta);
    LY_CHECK_GOTO(rc, cleanup);

    lyb_read(&cam_hints, sizeof cam_hints * 8, lybctx->parse_ctx);
    cam_hints = le32toh(cam_hints);

    /* parse value type */
    lyb_read_count((uint32_t *)&value_type, lybctx->parse_ctx);

    /* create the node */
    if (value_type == 0) {
        /* backup original options and use specific ones */
        prev_parse_opts = lybctx->parse_opts;
        prev_int_opts = lybctx->int_opts;
        lybctx->parse_opts = LYD_PARSE_ONLY | LYD_PARSE_OPAQ |
                (((snode->nodetype == LYS_ANYXML) || (prev_parse_opts & LYD_PARSE_ORDERED)) ? LYD_PARSE_ORDERED : 0);
        lybctx->int_opts = LYD_INTOPT_ANY | LYD_INTOPT_WITH_SIBLINGS;

        /* parse LYB siblings, restore options */
        rc = lyb_parse_siblings(lybctx, NULL, 0, &tree, NULL);
        lybctx->parse_opts = prev_parse_opts;
        lybctx->int_opts = prev_int_opts;
        LY_CHECK_GOTO(rc, cleanup);

        /* use the data tree value */
        rc = lyd_create_any(snode, tree, NULL, cam_hints, 1, 0, &node);
        LY_CHECK_GOTO(rc, cleanup);
        tree = NULL;
    } else if (value_type == 1) {
        /* string value */
        rc = lyb_read_string(&value, lybctx->parse_ctx);
        LY_CHECK_GOTO(rc, cleanup);

        /* use the string value */
        rc = lyd_create_any(snode, NULL, value, cam_hints, 1, 0, &node);
]=])
file(WRITE "${lyb}" "${source}")

# The text of an identity can have any prefix that the module of the expression knows,
# not only those in the expression.
set(nodes "${directory}/schema_compile_node.c")
file(SHA256 "${nodes}" digest)
if(NOT digest STREQUAL "cf5a9d2df466561ca9a17a4442998c95238b9caecde512290572eea584468605")
    message(FATAL_ERROR "Review the libyang prefix workaround for this version")
endif()
file(READ "${nodes}" source)
replace_once([=[
/**
 * @brief Compile information from the when statement
]=] [=[
/* Add the prefixes of the module and of its imports, if the expression can use the text
 * of a node, in a function or a comparison. */
static LY_ERR
cam_add_prefixes(const struct ly_ctx *ctx, const struct lysp_module *pmod, const char *expr, struct lysc_prefix **prefixes)
{
    const struct lys_module *mod = pmod->mod;
    const char *prefix = pmod->is_submod ? ((const struct lysp_submodule *)pmod)->prefix : pmod->mod->prefix;
    struct lysc_prefix *item;
    LY_ARRAY_COUNT_TYPE u = 0, v;

    LY_CHECK_RET(!strpbrk(expr, "(="), LY_SUCCESS);
    while (1) {
        for (v = 0; (v < LY_ARRAY_COUNT(*prefixes)) && (((*prefixes)[v].mod != mod) || !(*prefixes)[v].prefix); ++v) {}
        if (mod && (v == LY_ARRAY_COUNT(*prefixes))) {
            LY_ARRAY_NEW_RET(ctx, *prefixes, item, LY_EMEM);
            item->prefix = strdup(prefix);
            LY_CHECK_ERR_RET(!item->prefix, LOGMEM(ctx), LY_EMEM);
            item->mod = mod;
        }
        LY_CHECK_RET(u == LY_ARRAY_COUNT(pmod->imports), LY_SUCCESS);
        mod = pmod->imports[u].module;
        prefix = pmod->imports[u++].prefix;
    }
}

/**
 * @brief Compile information from the when statement
]=])
replace_once([=[
            LY_VALUE_SCHEMA, ctx->pmod, &format, (void **)&(*when)->prefixes));
]=] [=[
            LY_VALUE_SCHEMA, ctx->pmod, &format, (void **)&(*when)->prefixes));
    LY_CHECK_RET(cam_add_prefixes(ctx->ctx, ctx->pmod, when_p->cond, &(*when)->prefixes));
]=])
replace_once([=[
            LY_VALUE_SCHEMA, must_p->arg.mod, &format, (void **)&must->prefixes));
]=] [=[
            LY_VALUE_SCHEMA, must_p->arg.mod, &format, (void **)&must->prefixes));
    LY_CHECK_RET(cam_add_prefixes(ctx->ctx, must_p->arg.mod, must_p->arg.str, &must->prefixes));
]=])
file(WRITE "${nodes}" "${source}")

# Another module can add cases to a choice at the top of a module. Their nodes are
# top-level nodes as well, but were only searched for in the module that adds them.
set(schema "${directory}/tree_schema.c")
file(SHA256 "${schema}" digest)
if(NOT digest STREQUAL "3de350ae2679913acb576f8fe4d20ae323fee4d5775fe4471430b72996d53499")
    message(FATAL_ERROR "Review the libyang schema search workaround for this version")
endif()
file(READ "${schema}" source)
replace_once([=[
LY_ERR
lys_find_child_node(const struct ly_ctx *ctx, const struct lysc_node *parent, const struct lys_module *mod,
]=] [=[
static ly_bool
cam_augments(const struct lys_module *mod, const struct lys_module *target)
{
    LY_ARRAY_COUNT_TYPE u;

    LY_ARRAY_FOR(target->augmented_by, u) {
        if (target->augmented_by[u] == mod) {
            return 1;
        }
    }
    return 0;
}

const struct lysc_node *
cam_find_schema(const struct lysc_node *parent, const struct lys_module *mod, const char *name, uint32_t name_len,
        uint32_t options)
{
    const struct lysc_node *node = NULL;
    const struct lys_module *owner = mod;
    uint32_t i = 0;

    do {
        while ((node = lys_getnext(node, parent, owner->compiled, options))) {
            if ((node->module == mod) && !ly_strncmp(node->name, name, name_len)) {
                return node;
            }
        }
        LY_CHECK_RET(parent, NULL);

        /* it can be in a choice of a module that this one augments */
        while ((owner = ly_ctx_get_module_iter(mod->ctx, &i)) &&
                ((owner == mod) || !owner->compiled || !cam_augments(mod, owner))) {}
    } while (owner);
    return NULL;
}

LY_ERR
lys_find_child_node(const struct ly_ctx *ctx, const struct lysc_node *parent, const struct lys_module *mod,
]=])
replace_once([=[
    const struct lysc_node *node = NULL;

    assert(name);
]=] [=[
    assert(name);
]=])
replace_once([=[
    if (mod && mod->implemented) {
        while ((node = lys_getnext(node, parent, mod->compiled, options))) {
            /* check module */
            if (node->module != mod) {
                continue;
            }

            /* check name */
            if (!ly_strncmp(node->name, name, name_len)) {
                *snode = node;
                return LY_SUCCESS;
            }
        }
    }
]=] [=[
    if (mod && mod->implemented) {
        *snode = cam_find_schema(parent, mod, name, name_len, options);
        LY_CHECK_RET(*snode, LY_SUCCESS);
    }
]=])
# Register internal yang:cam_json_raw annotation for preserving non-canonical JSON string
# spellings on modeled leaves inside anyxml without hiding them from XPath or XML.
replace_once([=[
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "lyds_tree", 0, &stmt->arg));
    stmt->format = LY_VALUE_SCHEMA;
    stmt->prefix_data = mod;
    stmt->kw = LY_STMT_TYPE;

    if (!prev_exts) {
        /* first extension instances */
]=] [=[
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "lyds_tree", 0, &stmt->arg));
    stmt->format = LY_VALUE_SCHEMA;
    stmt->prefix_data = mod;
    stmt->kw = LY_STMT_TYPE;

    /* add internal cam_json_raw, cam_meta_raw, and cam_ll_meta_len annotations on built-in yang module */
    LY_ARRAY_NEW_RET(PARSER_CTX(pctx), mod->exts, extp, LY_EMEM);
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "md:annotation", 0, &extp->name));
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "cam_json_raw", 0, &extp->argument));
    extp->format = LY_VALUE_SCHEMA;
    extp->prefix_data = mod;
    extp->parent = mod;
    extp->parent_stmt = LY_STMT_MODULE;
    extp->flags = LYS_INTERNAL;

    extp->child = stmt = calloc(1, sizeof *extp->child);
    LY_CHECK_ERR_RET(!stmt, LOGMEM(mod->mod->ctx), LY_EMEM);
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "type", 0, &stmt->stmt));
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "string", 0, &stmt->arg));
    stmt->format = LY_VALUE_SCHEMA;
    stmt->prefix_data = mod;
    stmt->kw = LY_STMT_TYPE;

    LY_ARRAY_NEW_RET(PARSER_CTX(pctx), mod->exts, extp, LY_EMEM);
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "md:annotation", 0, &extp->name));
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "cam_meta_raw", 0, &extp->argument));
    extp->format = LY_VALUE_SCHEMA;
    extp->prefix_data = mod;
    extp->parent = mod;
    extp->parent_stmt = LY_STMT_MODULE;
    extp->flags = LYS_INTERNAL;

    extp->child = stmt = calloc(1, sizeof *extp->child);
    LY_CHECK_ERR_RET(!stmt, LOGMEM(mod->mod->ctx), LY_EMEM);
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "type", 0, &stmt->stmt));
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "string", 0, &stmt->arg));
    stmt->format = LY_VALUE_SCHEMA;
    stmt->prefix_data = mod;
    stmt->kw = LY_STMT_TYPE;

    LY_ARRAY_NEW_RET(PARSER_CTX(pctx), mod->exts, extp, LY_EMEM);
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "md:annotation", 0, &extp->name));
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "cam_ll_meta_len", 0, &extp->argument));
    extp->format = LY_VALUE_SCHEMA;
    extp->prefix_data = mod;
    extp->parent = mod;
    extp->parent_stmt = LY_STMT_MODULE;
    extp->flags = LYS_INTERNAL;

    extp->child = stmt = calloc(1, sizeof *extp->child);
    LY_CHECK_ERR_RET(!stmt, LOGMEM(mod->mod->ctx), LY_EMEM);
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "type", 0, &stmt->stmt));
    LY_CHECK_RET(lysdict_insert(mod->mod->ctx, "string", 0, &stmt->arg));
    stmt->format = LY_VALUE_SCHEMA;
    stmt->prefix_data = mod;
    stmt->kw = LY_STMT_TYPE;

    if (!prev_exts) {
        /* first extension instances */
]=])
file(WRITE "${schema}" "${source}")

# LYB finds a top-level node among those of the module that is written with it.
set(printer "${directory}/printer_lyb.c")
file(SHA256 "${printer}" digest)
if(NOT digest STREQUAL "520aed614cd05131dd32d344a7f87d4e8a49f14c25905f46c7d5b373bcefe951")
    message(FATAL_ERROR "Review the libyang LYB module workaround for this version")
endif()
file(READ "${printer}" source)
replace_once("    mod = sibling->module;" "    mod = lysc_owner_module(sibling);")
replace_once("lysc_data_parent(schema), schema->module->compiled," "lysc_data_parent(schema), lysc_owner_module(schema)->compiled,")
replace_once("lyb_print_module_idx(node->schema->module, lybctx->print_ctx)"
             "lyb_print_module_idx(lysc_owner_module(node->schema), lybctx->print_ctx)")
replace_once([=[
            /* write full module info in non-shrink mode */
            LY_CHECK_RET(lyb_print_module(node->schema->module, lybctx->print_ctx));
]=] [=[
            /* write full module info in non-shrink mode */
            LY_CHECK_RET(lyb_print_module(lysc_owner_module(node->schema), lybctx->print_ctx));
]=])
replace_once("(node->schema->module != prev_mod)" "(lysc_owner_module(node->schema) != prev_mod)")
replace_once("prev_mod = node->schema ? node->schema->module : NULL;" "prev_mod = lysc_owner_module(node->schema);")
# Compact LYB left out given nodes with the default value, too. Reading it again could
# then select another case of a choice. Leave out only what validation adds again.
replace_once([=[
/**
 * @brief Print all leaflist nodes which belong to same schema.
]=] [=[
/**
 * @brief Get the last one of the nodes from @p node on that are left out together.
 *
 * @param[in] node First node.
 * @param[in] lybctx LYB context.
 * @return Last node to leave out, NULL if @p node is printed.
 */
static const struct lyd_node *
cam_left_out(const struct lyd_node *node, const struct lyd_lyb_ctx *lybctx)
{
    const struct lyd_node *iter, *next, *last = NULL;
    const struct lyd_meta *meta;

    if ((lybctx->print_options & LYD_PRINT_WD_TRIM) && node->schema && (node->schema->nodetype & LYD_NODE_TERM)) {
        return lyd_node_should_print(node, LYD_PRINT_WD_TRIM) ? NULL : node;
    } else if (!lybctx->print_ctx->shrink || !(node->flags & LYD_DEFAULT)) {
        return NULL;
    }

    /* validation adds nothing inside anydata */
    for (iter = lyd_parent(node); iter; iter = lyd_parent(iter)) {
        if (iter->schema && (iter->schema->nodetype & LYD_NODE_ANY)) {
            return NULL;
        }
    }

    /* it adds no metadata, and all entries of a leaf-list or none */
    LY_LIST_FOR(node, next) {
        if (next->schema != node->schema) {
            break;
        } else if (!(next->flags & LYD_DEFAULT)) {
            return NULL;
        }
        LYD_TREE_DFS_BEGIN(next, iter) {
            LY_LIST_FOR(iter->meta, meta) {
                if (lyd_metadata_should_print(meta)) {
                    return NULL;
                }
            }
            LYD_TREE_DFS_END(next, iter)
        }
        last = next;
    }
    return last;
}

/**
 * @brief Print all leaflist nodes which belong to same schema.
]=])
replace_once([=[
        /* write leaf data */
        LY_CHECK_RET(lyb_print_node_leaf(node, lybctx));
        *printed_node = node;
]=] [=[
        *printed_node = node;
        if ((lybctx->print_options & LYD_PRINT_WD_TRIM) && cam_left_out(node, lybctx)) {
            continue;
        }

        /* write leaf data */
        LY_CHECK_RET(lyb_print_node_leaf(node, lybctx));
]=])
replace_once([=[
    const struct lyd_node *node = *printed_node;

    if (lybctx->print_ctx->shrink && !lyd_node_should_print(node, LYD_PRINT_WD_TRIM)) {
        /* not printing default nodes */
        return LY_SUCCESS;
    }
]=] [=[
    const struct lyd_node *node = *printed_node, *left_out;

    left_out = cam_left_out(node, lybctx);
    if (left_out) {
        /* not printing default nodes */
        *printed_node = left_out;
        return LY_SUCCESS;
    }
]=])
# The tag for a default was written as a string and read as a boolean, which crashed. LYB
# has a flag for a default that validation has added, so it does not need the tag.
replace_range("    /* with-defaults */
" "    /* count metadata */
" "")
replace_once([=[
    const struct lys_module *wd_mod = NULL;
]=] "
")
replace_once([=[
    if (wd_mod) {
        ++count;
    }
]=] "
")
replace_range("    if (wd_mod) {
        /* write the \"default\" metadata */
" "    /* write all the node metadata */
" "")
# Round-trip internal yang:cam_json_raw, yang:cam_meta_raw, and yang:cam_ll_meta_len metadata across same-build LYB.
replace_once([=[
    LY_LIST_FOR(node->meta, iter) {
        if (!lyd_metadata_should_print(iter)) {
            continue;
        }
        if (count == LYB_METADATA_END_COUNT - 1) {
]=] [=[
    LY_LIST_FOR(node->meta, iter) {
        if (!lyd_metadata_should_print(iter) && strcmp(iter->name, "cam_json_raw") &&
                strcmp(iter->name, "cam_meta_raw") && strcmp(iter->name, "cam_ll_meta_len")) {
            continue;
        }
        if (count == LYB_METADATA_END_COUNT - 1) {
]=])
replace_once([=[
    /* write all the node metadata */
    LY_LIST_FOR(node->meta, iter) {
        if (!lyd_metadata_should_print(iter)) {
            continue;
        }
]=] [=[
    /* write all the node metadata */
    LY_LIST_FOR(node->meta, iter) {
        if (!lyd_metadata_should_print(iter) && strcmp(iter->name, "cam_json_raw") &&
                strcmp(iter->name, "cam_meta_raw") && strcmp(iter->name, "cam_ll_meta_len")) {
            continue;
        }
]=])
# Preserve opaque and anyxml/anydata hints across same-build LYB round-trips.
replace_once([=[
    } else {
        LOGERR(lybctx->parse_ctx->ctx, LY_EINT, "Unexpected opaque node format.");
        return LY_EINT;
    }

    /* value prefixes */
]=] [=[
    } else {
        LOGERR(lybctx->parse_ctx->ctx, LY_EINT, "Unexpected opaque node format.");
        return LY_EINT;
    }

    {
        uint64_t cam_hints = htole64((uint64_t)opaq->hints);
        LY_CHECK_RET(lyb_write(&cam_hints, 32, lybctx->print_ctx));
    }

    /* value prefixes */
]=])
replace_once([=[
    /* write necessary basic data */
    LY_CHECK_RET(lyb_print_node_header((struct lyd_node *)anydata, lybctx));

    /* write anydata value type */
]=] [=[
    /* write necessary basic data */
    LY_CHECK_RET(lyb_print_node_header((struct lyd_node *)anydata, lybctx));

    {
        uint64_t cam_hints = htole64((uint64_t)anydata->hints);
        LY_CHECK_RET(lyb_write(&cam_hints, 32, lybctx->print_ctx));
    }

    /* write anydata value type */
]=])
file(WRITE "${printer}" "${source}")

# WithDefaultsTrim left out the string "1" of a union if the default is the number 1,
# because their text is the same. Reading the data again gave the number.
set(values "${directory}/tree_data_common.c")
file(SHA256 "${values}" digest)
if(NOT digest STREQUAL "4bd1676f5fdf334ed7f8f0a7261ec61c84209a60a305c026750e051268fd1a37")
    message(FATAL_ERROR "Review the libyang default value workaround for this version")
endif()
file(READ "${values}" source)
replace_once([=[
LIBYANG_API_DEF ly_bool
lyd_is_default(const struct lyd_node *node)
]=] [=[
static ly_bool
cam_has_default(const struct lyd_node *node, const struct lysc_value *dflt)
{
    const struct ly_ctx *ctx = node->schema->module->ctx;
    const struct lyd_value *value = &((const struct lyd_node_term *)node)->value;
    const struct lysc_type *type = ((const struct lysc_node_leaf *)node->schema)->type;
    const struct lyplg_type *plugin = LYSC_GET_TYPE_PLG(type->plugin_ref);
    struct lyd_value other = {0};
    struct ly_err_item *err = NULL;
    uint32_t *prev_lo, temp_lo = 0;
    ly_bool equal, stored;
    LY_ERR rc;

    prev_lo = ly_temp_log_options(&temp_lo);
    rc = plugin->store(ctx, type, dflt->str, strlen(dflt->str) * 8, 0, LY_VALUE_SCHEMA_RESOLVED, dflt->prefixes,
            LYD_HINT_SCHEMA, node->schema, &other, NULL, &err);
    stored = !rc || (rc == LY_EINCOMPLETE);
    if (stored) {
        /* the nodes around it can decide about the member type and the text */
        rc = cam_can_change(type) ? plugin->validate_tree(ctx, type, node, node, &other, &err) : LY_SUCCESS;
    }
    ly_temp_log_options(prev_lo);
    ly_err_free(err);
    equal = !rc && !LYSC_GET_TYPE_PLG(value->realtype->plugin_ref)->compare(ctx, value, &other);
    if (stored) {
        plugin->free(ctx, &other);
    }
    return equal;
}

LIBYANG_API_DEF ly_bool
lyd_is_default(const struct lyd_node *node)
]=])
replace_once("!lysc_value_cmp(node->schema, node, &leaf->dflt, lyd_get_value(node))" "cam_has_default(node, &leaf->dflt)")
replace_once("!lysc_value_cmp(node->schema, node, &llist->dflts[u], lyd_get_value(node))" "cam_has_default(node, &llist->dflts[u])")
# A default that becomes a given node is a new one, so no validation has found its condition
# true or accepted its case. Otherwise the next one can remove it, and reports nothing.
replace_once([=[
void
lyd_np_cont_dflt_del(struct lyd_node *parent)
{
    while (parent && (parent->flags & LYD_DEFAULT)) {
        parent->flags &= ~LYD_DEFAULT;
]=] [=[
/* Whether a container had data that stays before it got its last given child. */
static ly_bool
cam_stayed(const struct lyd_node *node)
{
    const struct lyd_node *child;
    uint32_t count = 0;

    LY_LIST_FOR(lyd_child(node), child) {
        count += cam_stays(child, 0);
    }
    return node->meta || (count > 1);
}

void
lyd_np_cont_dflt_del(struct lyd_node *parent)
{
    ly_bool stayed = 0;

    while (parent && (parent->flags & LYD_DEFAULT)) {
        /* a container with annotations was no default for the caller, nor are those around it */
        stayed |= cam_stayed(parent);
        parent->flags &= ~(LYD_DEFAULT | CAM_IMPLICIT_CONT);
        parent->flags &= stayed ? ~0u : ~(LYD_WHEN_TRUE | CAM_CHECKED);
        parent->flags |= stayed ? 0 : LYD_NEW;
]=])
# Treat yang:cam_json_raw as internal metadata so XML/JSON metadata printers and XPath @* hide it.
replace_once([=[
LIBYANG_API_DEF const struct lysc_node *
lyd_node_schema(const struct lyd_node *node)
{
    const struct lysc_node *schema = NULL;
    const struct lyd_node *prev_iter = NULL, *iter;
    const struct lys_module *mod;

    if (!node) {
        return NULL;
    } else if (node->schema) {
        return node->schema;
    }
]=] [=[
ly_bool cam_tree_in_anyxml(const struct lyd_node *node);

LIBYANG_API_DEF const struct lysc_node *
lyd_node_schema(const struct lyd_node *node)
{
    const struct lysc_node *schema = NULL;
    const struct lyd_node *prev_iter = NULL, *iter;
    const struct lys_module *mod;

    if (!node) {
        return NULL;
    } else if (node->schema) {
        return node->schema;
    }
    if (cam_tree_in_anyxml(node)) {
        return NULL;
    }
]=])
replace_once([=[
    if (!strcmp(meta->annotation->module->name, "yang") && !strcmp(arg, "lyds_tree")) {
        return 1;
    }
]=] [=[
    if (!strcmp(meta->annotation->module->name, "yang") &&
            (!strcmp(arg, "lyds_tree") || !strcmp(arg, "cam_json_raw") || !strcmp(arg, "cam_meta_raw") ||
            !strcmp(arg, "cam_ll_meta_len"))) {
        return 1;
    }
]=])
# When diffing an anyxml node whose JSON children cannot be serialized as XML,
# fall back to JSON for yang:orig-value instead of failing lyd_any_value_str.
replace_once([=[
    if (a->child) {
        /* print into a string */
        LY_CHECK_RET(lyd_print_mem(value_str, a->child, format, LYD_PRINT_SIBLINGS));
    } else {
]=] [=[
    if (a->child) {
        /* print into a string */
        if ((format == LYD_XML) && (any->schema->nodetype == LYS_ANYXML)) {
            uint32_t *prev_lo, temp_lo = 0;
            LY_ERR rc;

            prev_lo = ly_temp_log_options(&temp_lo);
            rc = lyd_print_mem(value_str, a->child, format, LYD_PRINT_SIBLINGS);
            ly_temp_log_options(prev_lo);
            if (rc) {
                free(*value_str);
                *value_str = NULL;
                LY_CHECK_RET(lyd_print_mem(value_str, a->child, LYD_JSON, LYD_PRINT_SIBLINGS));
            }
        } else {
            LY_CHECK_RET(lyd_print_mem(value_str, a->child, format, LYD_PRINT_SIBLINGS));
        }
    } else {
]=])
# Guard against NULL opaq->value and non-scalar representations (object/array/bare null)
# on opaque terminal nodes when reporting validation errors.
replace_once([=[
        /* check value */
        opaq_k = (struct lyd_node_opaq *)child;
        ret = ly_value_validate(LYD_CTX(node), key, opaq_k->value, strlen(opaq_k->value) * 8, opaq_k->format,
                opaq_k->val_prefix_data, opaq_k->hints);
]=] [=[
        /* check value */
        opaq_k = (struct lyd_node_opaq *)child;
        if (!opaq_k->value || opaq_k->child ||
                (opaq_k->hints & (0x00040000u | 0x00080000u | LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST))) {
            LOGVAL(LYD_CTX(node), child, LYVE_DATA, "Invalid representation for key \"%s\".", key->name);
            ret = LY_EVALID;
            goto cleanup;
        }
        ret = ly_value_validate(LYD_CTX(node), key, opaq_k->value, strlen(opaq_k->value) * 8, opaq_k->format,
                opaq_k->val_prefix_data, opaq_k->hints);
]=])
replace_once([=[
    if (snode->nodetype & LYD_NODE_TERM) {
        /* leaf / leaf-list */
        rc = ly_value_validate(ctx, snode, opaq->value, strlen(opaq->value) * 8, opaq->format, opaq->val_prefix_data,
                opaq->hints);
        LY_CHECK_GOTO(rc, cleanup);
]=] [=[
    if (snode->nodetype & LYD_NODE_TERM) {
        /* leaf / leaf-list */
        if (!opaq->value || opaq->child ||
                (opaq->hints & (0x00040000u | 0x00080000u | LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST))) {
            LOGVAL(ctx, NULL, LYVE_DATA, "Invalid representation for %s \"%s\".",
                    lys_nodetype2str(snode->nodetype), snode->name);
            rc = LY_EVALID;
            goto cleanup;
        }
        rc = ly_value_validate(ctx, snode, opaq->value, strlen(opaq->value) * 8, opaq->format, opaq->val_prefix_data,
                opaq->hints);
        LY_CHECK_GOTO(rc, cleanup);
]=])
file(WRITE "${values}" "${source}")

# A container without other content was left out with its annotations.
set(out "${directory}/out.c")
file(SHA256 "${out}" digest)
if(NOT digest STREQUAL "4862de8d8c11965db81b61e39263891a63eccc65a04ef9e22c4775ce1e5ca0e1")
    message(FATAL_ERROR "Review the libyang container annotation workaround for this version")
endif()
file(READ "${out}" source)
replace_once([=[
LIBYANG_API_DEF ly_bool
lyd_node_should_print(const struct lyd_node *node, uint32_t options)
]=] [=[
/**
 * @brief Check whether a container without other content is printed.
 *
 * It is for its annotations (RFC 7952 section 5.1), or for a container in it.
 *
 * @param[in] node Node to check.
 * @param[in] options Printer options.
 * @return Whether it is.
 */
static ly_bool
cam_print_container(const struct lyd_node *node, uint32_t options)
{
    const struct lyd_node *child;
    const struct lyd_meta *meta;

    if (!lysc_is_np_cont(node->schema)) {
        return 0;
    }
    LY_LIST_FOR(node->meta, meta) {
        if (lyd_metadata_should_print(meta)) {
            return 1;
        }
    }
    LY_LIST_FOR(lyd_child(node), child) {
        if (lyd_node_should_print(child, options)) {
            return 1;
        }
    }
    return 0;
}

LIBYANG_API_DEF ly_bool
lyd_node_should_print(const struct lyd_node *node, uint32_t options)
]=])
replace_once([=[
            /* implicit default node/NP container with only default nodes */
            return 0;
]=] [=[
            /* implicit default node/NP container with only default nodes */
            return cam_print_container(node, options);
]=])
replace_range([=[
            LY_LIST_FOR(lyd_child(node), elem) {
]=]
              [=[
        }
    } else if ((node->flags & LYD_DEFAULT) && (node->schema->nodetype == LYS_CONTAINER)) {
]=] [=[
            return cam_print_container(node, options);
]=])
# This looked at all nodes below, and again for each container among them, so each level
# of containers doubled the time.
replace_range([=[
        /* avoid empty default containers */
]=]
              [=[
    } else if ((node->flags & LYD_DEFAULT) && !(options & LYD_PRINT_WD_MASK) && !(node->schema->flags & LYS_CONFIG_R)) {
]=] [=[
        /* avoid empty default containers */
        return cam_print_container(node, options);
]=])
file(WRITE "${out}" "${source}")

# The annotations of a leaf-list are an array beside that of its values. It also had places
# for the entries that WithDefaultsTrim or a missing Siblings leaves out. If the last entry
# was left out, the array was printed later, outside the parent.
set(json "${directory}/printer_json.c")
file(SHA256 "${json}" digest)
if(NOT digest STREQUAL "f38f928285b40f5ad9b69382614a4ac53aee74e00ff631cc10a76cd0a899f87b")
    message(FATAL_ERROR "Review the libyang leaf-list annotation workaround for this version")
endif()
file(READ "${json}" source)
# Compare opaque nodes by module as well as name so different modules print separate arrays.
replace_once([=[
static int
matching_node(const struct lyd_node *node1, const struct lyd_node *node2)
]=] [=[
const struct lysc_node *cam_opaque_schema(const struct lyd_node *parent_trg, const struct lyd_node *src);
ly_bool cam_same_opaque(const struct lyd_node *node1, const struct lyd_node *node2, ly_bool is_entry);
static uint32_t cam_opaq_hints(const struct lyd_node *parent, const struct lyd_node_opaq *node);

static ly_bool
cam_is_xml_ws(const char *val)
{
    for ( ; val && *val; ++val) {
        if ((*val != ' ') && (*val != '\t') && (*val != '\n') && (*val != '\r')) {
            return 0;
        }
    }
    return 1;
}

static ly_bool
cam_is_json_literal(const char *val, uint32_t hints)
{
    const char *p = val;

    if (!val || !val[0] || (hints & (LYD_VALHINT_STRING | LYD_VALHINT_OCTNUM | LYD_VALHINT_HEXNUM | LYD_VALHINT_NUM64))) {
        return 0;
    }
    if (hints & LYD_VALHINT_BOOLEAN) {
        return !strcmp(val, "true") || !strcmp(val, "false");
    }
    if (!(hints & LYD_VALHINT_DECNUM)) {
        return 0;
    }
    if (*p == '-') {
        ++p;
    }
    if (*p == '0') {
        ++p;
        if ((*p >= '0') && (*p <= '9')) {
            return 0;
        }
    } else if ((*p >= '1') && (*p <= '9')) {
        while ((*p >= '0') && (*p <= '9')) {
            ++p;
        }
    } else {
        return 0;
    }
    if (*p == '.') {
        ++p;
        if ((*p < '0') || (*p > '9')) {
            return 0;
        }
        while ((*p >= '0') && (*p <= '9')) {
            ++p;
        }
    }
    if ((*p == 'e') || (*p == 'E')) {
        ++p;
        if ((*p == '+') || (*p == '-')) {
            ++p;
        }
        if ((*p < '0') || (*p > '9')) {
            return 0;
        }
        while ((*p >= '0') && (*p <= '9')) {
            ++p;
        }
    }
    return *p == '\0';
}

static int
matching_node(const struct lyd_node *node1, const struct lyd_node *node2)
]=])
replace_once([=[
    if (!node1->schema) {
        /* compare node names */
        struct lyd_node_opaq *onode1 = (struct lyd_node_opaq *)node1;
        struct lyd_node_opaq *onode2 = (struct lyd_node_opaq *)node2;

        if ((onode1->name.name != onode2->name.name) || (onode1->name.prefix != onode2->name.prefix)) {
            return 0;
        }
    }
]=] [=[
    if (!node1->schema) {
        return cam_same_opaque(node1, node2, 0);
    }
]=])
# An open JSON array matches only siblings with the same parent, so a list inside
# its own anyxml/anydata opens a nested array instead of emitting malformed JSON.
replace_once([=[
    if (pctx->open.count && matching_node(node, pctx->open.dnodes[pctx->open.count - 1])) {
]=] [=[
    if (pctx->open.count && (node->parent == pctx->open.dnodes[pctx->open.count - 1]->parent) &&
            matching_node(node, pctx->open.dnodes[pctx->open.count - 1])) {
]=])
# Preserve explicit module prefix on typed children directly under anyxml (or anydata inside anyxml),
# and escape JSON member names in json_print_member2 (RFC 8259 section 7) while guarding null parent prefix.
replace_once([=[
static int
json_nscmp(const struct lyd_node *node1, const struct lysc_node *snode1, const struct lyd_node *node2)
{
]=] [=[
static ly_bool
cam_node_in_anyxml(const struct lyd_node *node)
{
    for ( ; node; node = lyd_parent(node)) {
        if (node->schema && (node->schema->nodetype == LYS_ANYXML)) {
            return 1;
        }
    }
    return 0;
}

static const char *
cam_find_meta_json_raw(const struct lyd_node *node, const struct lyd_meta *target)
{
    const struct lyd_meta *m;
    size_t mod_len, name_len;

    if (!node || !node->schema || !target) {
        return NULL;
    }
    mod_len = strlen(target->annotation->module->name);
    name_len = strlen(target->name);
    for (m = node->meta; m; m = m->next) {
        const char *v;
        if (strcmp(m->annotation->module->name, "yang") || strcmp(m->name, "cam_meta_raw")) {
            continue;
        }
        v = lyd_get_meta_value(m);
        if (v && !strncmp(v, target->annotation->module->name, mod_len) && (v[mod_len] == ':') &&
                !strncmp(v + mod_len + 1, target->name, name_len) && (v[mod_len + 1 + name_len] == '|')) {
            return v + mod_len + 1 + name_len + 1;
        }
    }
    return NULL;
}

static const char *
cam_find_ll_meta_len(const struct lyd_node *node)
{
    const struct lyd_meta *m;

    if (!node || !node->schema) {
        return NULL;
    }
    for (m = node->meta; m; m = m->next) {
        if (!strcmp(m->annotation->module->name, "yang") && !strcmp(m->name, "cam_ll_meta_len")) {
            return lyd_get_meta_value(m);
        }
    }
    return NULL;
}

static int
json_nscmp(const struct lyd_node *node1, const struct lysc_node *snode1, const struct lyd_node *node2)
{
]=])
replace_once([=[
    if (!snode1 || !node2) {
        return 1;
    } else if (snode1 && node2->schema) {
]=] [=[
    if (!snode1 || !node2 || (node2->schema && ((node2->schema->nodetype == LYS_ANYXML) ||
            ((node2->schema->nodetype == LYS_ANYDATA) && cam_node_in_anyxml(node2))))) {
        return 1;
    } else if (snode1 && node2->schema) {
]=])
replace_once([=[
static LY_ERR
json_print_member2(struct jsonpr_ctx *pctx, const struct lyd_node *parent, LY_VALUE_FORMAT format,
        const struct ly_opaq_name *name, ly_bool is_attr)
]=] [=[
static LY_ERR
cam_json_print_escaped(struct ly_out *out, const char *text)
{
    uint64_t i;

    if (!text) {
        return LY_SUCCESS;
    }

    for (i = 0; text[i]; i++) {
        const unsigned char byte = text[i];

        switch (byte) {
        case '"':
            ly_print_(out, "\\\"");
            break;
        case '\\':
            ly_print_(out, "\\\\");
            break;
        case '\r':
            ly_print_(out, "\\r");
            break;
        case '\t':
            ly_print_(out, "\\t");
            break;
        default:
            if (iscntrl(byte)) {
                ly_print_(out, "\\u%.4X", byte);
            } else {
                ly_write_(out, &text[i], 1);
            }
            break;
        }
    }

    return LY_SUCCESS;
}

static LY_ERR
json_print_member2(struct jsonpr_ctx *pctx, const struct lyd_node *parent, LY_VALUE_FORMAT format,
        const struct ly_opaq_name *name, ly_bool is_attr)
]=])
replace_once([=[
    /* print the member, strcmp because node prefix is in the schema dict, module_name in data dict */
    node_prefix(parent, parent ? parent->schema : NULL, &pmod_name, NULL);
    if (module_name && (!parent || strcmp(pmod_name, module_name))) {
        ly_print_(pctx->out, "%*s\"%s%s:%s\":%s", INDENT, is_attr ? "@" : "", module_name, name_str, DO_FORMAT ? " " : "");
    } else {
        ly_print_(pctx->out, "%*s\"%s%s\":%s", INDENT, is_attr ? "@" : "", name_str, DO_FORMAT ? " " : "");
    }
]=] [=[
    /* print the member, strcmp because node prefix is in the schema dict, module_name in data dict */
    node_prefix(parent, parent ? parent->schema : NULL, &pmod_name, NULL);
    ly_print_(pctx->out, "%*s\"%s", INDENT, is_attr ? "@" : "");
    if (module_name && (!parent || !pmod_name ||
            ((format == LY_VALUE_JSON) && parent->schema && ((parent->schema->nodetype == LYS_ANYXML) ||
            ((parent->schema->nodetype == LYS_ANYDATA) && cam_node_in_anyxml(parent)))) ||
            strcmp(pmod_name, module_name))) {
        cam_json_print_escaped(pctx->out, module_name);
        ly_write_(pctx->out, ":", 1);
    }
    cam_json_print_escaped(pctx->out, name_str);
    ly_print_(pctx->out, "\":%s", DO_FORMAT ? " " : "");
]=])
# The name of an annotation always has its module (RFC 7952 section 5.2.1),
# and valid XML/JSON attributes format according to their declared md:annotation type.
replace_once([=[
    struct lyd_attr *attr;

    for (attr = node->attr; attr; attr = attr->next) {
        json_print_member2(pctx, &node->node, attr->format, &attr->name, 0);

        if (attr->hints & (LYD_VALHINT_STRING | LYD_VALHINT_OCTNUM | LYD_VALHINT_HEXNUM | LYD_VALHINT_NUM64)) {
            json_print_string(pctx->out, attr->value);
        } else if (attr->hints & (LYD_VALHINT_BOOLEAN | LYD_VALHINT_DECNUM)) {
]=] [=[
    struct lyd_attr *attr;
    struct lyd_meta *meta;
    uint32_t *prev_lo, temp_lo = 0;
    LY_ERR rc;

    for (attr = node->attr; attr; attr = attr->next) {
        json_print_member2(pctx, NULL, attr->format, &attr->name, 0);

        meta = NULL;
        if (attr->name.module_ns) {
            prev_lo = ly_temp_log_options(&temp_lo);
            lyd_new_meta2(pctx->ctx, NULL, 0, attr, &meta);
            ly_temp_log_options(prev_lo);
        }
        if (meta) {
            rc = json_print_value(pctx, pctx->ctx, &meta->value, NULL);
            lyd_free_meta_single(meta);
            LY_CHECK_RET(rc);
            LEVEL_PRINTED;
            continue;
        }
        if (attr->hints & (LYD_VALHINT_STRING | LYD_VALHINT_OCTNUM | LYD_VALHINT_HEXNUM | LYD_VALHINT_NUM64)) {
            json_print_string(pctx->out, attr->value);
        } else if (cam_is_json_literal(attr->value, attr->hints)) {
]=])
replace_once([=[
        if ((iter->schema && (node_has_printable_meta(iter) || iter_wdmod)) || (opaq && opaq->attr)) {
]=] [=[
        if ((iter->schema && (node_has_printable_meta(iter) || iter_wdmod)) || (!iter->schema && ((const struct lyd_node_opaq *)iter)->attr)) {
]=])
# Print original JSON string literal when stored via internal yang:cam_json_raw inside anyxml.
replace_once([=[
static LY_ERR
json_print_leaf(struct jsonpr_ctx *pctx, const struct lyd_node *node)
{
    LY_CHECK_RET(json_print_member(pctx, node, NULL, 0));
    LY_CHECK_RET(json_print_value(pctx, LYD_CTX(node), &((const struct lyd_node_term *)node)->value, node->schema->module));
]=] [=[
static LY_ERR
cam_json_print_term_value(struct jsonpr_ctx *pctx, const struct lyd_node *node)
{
    const struct lyd_meta *m;

    if (cam_node_in_anyxml(node)) {
        for (m = node->meta; m; m = m->next) {
            if (!strcmp(m->annotation->module->name, "yang") && !strcmp(m->name, "cam_json_raw")) {
                return json_print_string(pctx->out, lyd_get_meta_value(m));
            }
        }
    }
    return json_print_value(pctx, LYD_CTX(node), &((const struct lyd_node_term *)node)->value, node->schema->module);
}

static LY_ERR
json_print_leaf(struct jsonpr_ctx *pctx, const struct lyd_node *node)
{
    LY_CHECK_RET(json_print_member(pctx, node, NULL, 0));
    LY_CHECK_RET(cam_json_print_term_value(pctx, node));
]=])
replace_once([=[
        ly_print_(pctx->out, "%*s\"%s:%s\":%s", INDENT, meta->annotation->module->name, meta->name, DO_FORMAT ? " " : "");
        LY_CHECK_RET(json_print_value(pctx, LYD_CTX(node), &meta->value, NULL));
]=] [=[
        ly_print_(pctx->out, "%*s\"%s:%s\":%s", INDENT, meta->annotation->module->name, meta->name, DO_FORMAT ? " " : "");
        if (cam_node_in_anyxml(lyd_parent(node))) {
            const char *cam_raw = cam_find_meta_json_raw(node, meta);
            if (cam_raw) {
                LY_CHECK_RET(json_print_string(pctx->out, cam_raw));
            } else {
                LY_CHECK_RET(json_print_value(pctx, LYD_CTX(node), &meta->value, NULL));
            }
        } else {
            LY_CHECK_RET(json_print_value(pctx, LYD_CTX(node), &meta->value, NULL));
        }
]=])
replace_once([=[
        assert(node->schema->nodetype == LYS_LEAFLIST);

        LY_CHECK_RET(json_print_value(pctx, LYD_CTX(node), &((const struct lyd_node_term *)node)->value, node->schema->module));
]=] [=[
        assert(node->schema->nodetype == LYS_LEAFLIST);

        LY_CHECK_RET(cam_json_print_term_value(pctx, node));
]=])
replace_once([=[
            if (wd_mod || node_has_printable_meta(node)) {
                /* we will be printing metadata for these siblings */
                pctx->first_leaflist = node;
            }
]=] [=[
            if (wd_mod || node_has_printable_meta(node) ||
                    (cam_node_in_anyxml(lyd_parent(node)) && cam_find_ll_meta_len(node))) {
                /* we will be printing metadata for these siblings */
                pctx->first_leaflist = node;
            }
]=])
# RFC 7952 section 5.2.2 places anydata annotations inside the object's "@" member,
# while section 5.2.3 keeps anyxml annotations as sibling "@name".
replace_once([=[
    if (any->child) {
        /* print as an object */
        ly_print_(pctx->out, "{%s", DO_FORMAT ? "\n" : "");
        LEVEL_INC;

        /* close opening tag and print data */
        prev_parent = pctx->parent;
        prev_opts = pctx->options;
        pctx->parent = &any->node;
        pctx->options &= ~LYD_PRINT_SIBLINGS;
        LY_LIST_FOR(any->child, iter) {
            ret = json_print_node(pctx, iter);
            LY_CHECK_ERR_RET(ret, LEVEL_DEC, ret);
        }
        pctx->parent = prev_parent;
        pctx->options = prev_opts;
]=] [=[
    if (any->child || ((any->schema->nodetype == LYS_ANYDATA) && node_has_printable_meta(&any->node))) {
        /* print as an object */
        ly_print_(pctx->out, "{%s", DO_FORMAT ? "\n" : "");
        LEVEL_INC;

        if (any->schema->nodetype == LYS_ANYDATA) {
            ret = json_print_attributes(pctx, &any->node, 1);
            LY_CHECK_ERR_RET(ret, LEVEL_DEC, ret);
        }

        if (any->child) {
            /* close opening tag and print data */
            prev_parent = pctx->parent;
            prev_opts = pctx->options;
            pctx->parent = &any->node;
            pctx->options &= ~LYD_PRINT_SIBLINGS;
            LY_LIST_FOR(any->child, iter) {
                ret = json_print_node(pctx, iter);
                LY_CHECK_ERR_RET(ret, LEVEL_DEC, ret);
            }
            pctx->parent = prev_parent;
            pctx->options = prev_opts;
        }
]=])
replace_once([=[
    LY_CHECK_RET(json_print_any_content(pctx, (struct lyd_node_any *)node));
    LEVEL_PRINTED;

    /* print attributes as sibling */
    json_print_attributes(pctx, node, 0);
]=] [=[
    LY_CHECK_RET(json_print_any_content(pctx, (struct lyd_node_any *)node));
    LEVEL_PRINTED;

    if (node->schema->nodetype != LYS_ANYDATA) {
        /* print attributes as sibling */
        LY_CHECK_RET(json_print_attributes(pctx, node, 0));
    }
]=])
# Resolve schema container/array hints, container metadata, and schema-typed opaque scalar values.
replace_once([=[
    if (node->meta || child || ((pctx->options & LYD_PRINT_EMPTY_LEAF_LIST) &&
            json_print_next_empty_leaf_list(pctx, lysc_node_child(node->schema), lyd_child(node)))) {
        has_content = 1;
    }
    if (!node->schema) {
        opaq = (struct lyd_node_opaq *)node;
    }

    if ((node->schema && (node->schema->nodetype == LYS_LIST)) ||
            (opaq && (opaq->hints != LYD_HINT_DATA) && (opaq->hints & LYD_NODEHINT_LIST))) {
        ly_print_(pctx->out, "%s%*s{%s", (is_open_array(pctx, node) && (pctx->level_printed >= pctx->level)) ?
                (DO_FORMAT ? ",\n" : ",") : "", INDENT, (DO_FORMAT && has_content) ? "\n" : "");
    } else {
        ly_print_(pctx->out, "%s{%s", (is_open_array(pctx, node) && (pctx->level_printed >= pctx->level)) ? "," : "",
                (DO_FORMAT && has_content) ? "\n" : "");
    }
    LEVEL_INC;

    json_print_attributes(pctx, node, 1);
]=] [=[
    ly_bool cam_anyxml = 0;

    if (!node->schema) {
        opaq = (struct lyd_node_opaq *)node;
        snode = cam_opaque_schema(node->parent, node);
        cam_anyxml = snode && (snode->nodetype == LYS_ANYXML);
    }
    if (node->meta || (opaq && !cam_anyxml && opaq->attr) || child || ((pctx->options & LYD_PRINT_EMPTY_LEAF_LIST) &&
            json_print_next_empty_leaf_list(pctx, lysc_node_child(node->schema), lyd_child(node)))) {
        has_content = 1;
    }

    if ((node->schema && (node->schema->nodetype == LYS_LIST)) ||
            (opaq && (cam_opaq_hints(node->parent, opaq) & LYD_NODEHINT_LIST))) {
        ly_print_(pctx->out, "%s%*s{%s", (is_open_array(pctx, node) && (pctx->level_printed >= pctx->level)) ?
                (DO_FORMAT ? ",\n" : ",") : "", INDENT, (DO_FORMAT && has_content) ? "\n" : "");
    } else {
        ly_print_(pctx->out, "%s{%s", (is_open_array(pctx, node) && (pctx->level_printed >= pctx->level)) ? "," : "",
                (DO_FORMAT && has_content) ? "\n" : "");
    }
    LEVEL_INC;

    if (!cam_anyxml) {
        LY_CHECK_RET(json_print_attributes(pctx, node, 1));
    }
]=])
replace_once([=[
static LY_ERR
json_print_opaq(struct jsonpr_ctx *pctx, const struct lyd_node_opaq *node)
]=] [=[
static uint32_t
cam_opaq_hints(const struct lyd_node *parent, const struct lyd_node_opaq *node)
{
    const struct lysc_node *snode;
    uint32_t raw_hints = node->hints & 0x0000FFFFu;
    uint32_t hints = (raw_hints == LYD_HINT_DATA) ? 0 : raw_hints;

    if (node->format == LY_VALUE_XML) {
        snode = cam_opaque_schema(parent, &node->node);
        if (snode && (snode->nodetype == LYS_LEAFLIST) && !node->child) {
            hints = (hints & ~(LYD_NODEHINT_LIST | LYD_NODEHINT_CONTAINER)) | LYD_NODEHINT_LEAFLIST;
        } else if (snode && (snode->nodetype == LYS_LIST) && (node->child || cam_is_xml_ws(node->value))) {
            hints = (hints & ~(LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_CONTAINER)) | LYD_NODEHINT_LIST;
        } else if (snode && (snode->nodetype & (LYS_CONTAINER | LYS_ANYDATA)) &&
                (node->child || cam_is_xml_ws(node->value))) {
            hints = (hints & ~(LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) | LYD_NODEHINT_CONTAINER;
        }
    }
    if ((hints & (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST)) == (LYD_NODEHINT_LEAFLIST | LYD_NODEHINT_LIST)) {
        hints &= node->child ? ~LYD_NODEHINT_LEAFLIST : ~LYD_NODEHINT_LIST;
    }
    return hints;
}

static LY_ERR
json_print_opaq(struct jsonpr_ctx *pctx, const struct lyd_node_opaq *node)
]=])
replace_once([=[
    if (node->child || (hints & LYD_NODEHINT_LIST) || (hints & LYD_NODEHINT_CONTAINER)) {
        LY_CHECK_RET(json_print_inner(pctx, &node->node));
        LEVEL_PRINTED;
    } else {
]=] [=[
    const struct lysc_node *cam_snode = cam_opaque_schema(node->parent, &node->node);
    ly_bool cam_anyxml = cam_snode && (cam_snode->nodetype == LYS_ANYXML);

    if (node->child || (hints & LYD_NODEHINT_LIST) || (hints & LYD_NODEHINT_CONTAINER)) {
        LY_CHECK_RET(json_print_inner(pctx, &node->node));
        LEVEL_PRINTED;
        if (cam_anyxml && !(hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) {
            LY_CHECK_RET(json_print_attributes(pctx, (const struct lyd_node *)node, 0));
        }
    } else {
]=])
replace_once([=[
        if (hints & LYD_VALHINT_EMPTY) {
            ly_print_(pctx->out, "[null]");
        } else if ((hints & (LYD_VALHINT_BOOLEAN | LYD_VALHINT_DECNUM)) && !(hints & LYD_VALHINT_NUM64)) {
            ly_print_(pctx->out, "%s", node->value);
        } else {
            /* string or a large number */
            json_print_string(pctx->out, node->value);
        }
]=] [=[
        struct lyd_node *cam_term = NULL;
        uint32_t *cam_prev_lo, cam_temp_lo = 0;
        LY_ERR cam_rc;

        if (cam_snode && (cam_snode->nodetype & LYD_NODE_TERM) && !(node->hints & (0x00040000u | 0x00080000u)) &&
                !((node->format == LY_VALUE_JSON) && cam_node_in_anyxml(&node->node))) {
            const char *cam_val = node->value ? node->value : "";
            cam_prev_lo = ly_temp_log_options(&cam_temp_lo);
            lyd_create_term(cam_snode, NULL, cam_val, strlen(cam_val) * 8, 1, 1, NULL, node->format,
                    node->val_prefix_data, (node->format == LY_VALUE_XML) ? LYD_HINT_DATA : (node->hints & 0x0000FFFFu),
                    NULL, &cam_term);
            ly_temp_log_options(cam_prev_lo);
        }
        if (cam_term) {
            cam_rc = json_print_value(pctx, pctx->ctx, &((struct lyd_node_term *)cam_term)->value, NULL);
            lyd_free_tree(cam_term);
            LY_CHECK_RET(cam_rc);
        } else if (hints & LYD_VALHINT_EMPTY) {
            ly_print_(pctx->out, "[null]");
        } else if (node->hints & 0x00040000u) {
            ly_print_(pctx->out, "null");
        } else if (node->hints & 0x00080000u) {
            ly_print_(pctx->out, "%s", node->value);
        } else if (cam_is_json_literal(node->value, hints)) {
            ly_print_(pctx->out, "%s", node->value);
        } else {
            /* string or a large number */
            json_print_string(pctx->out, node->value);
        }
]=])
replace_once([=[
        if (!(hints & LYD_NODEHINT_LEAFLIST)) {
            /* attributes */
            json_print_attributes(pctx, (const struct lyd_node *)node, 0);
        } else if (!pctx->first_leaflist && node->attr) {
            /* attributes printed later */
            pctx->first_leaflist = &node->node;
        }

    }
    if (last && (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) {
        json_print_array_close(pctx);
        LEVEL_PRINTED;
    }
]=] [=[
        if (!(hints & LYD_NODEHINT_LEAFLIST)) {
            /* attributes */
            LY_CHECK_RET(json_print_attributes(pctx, (const struct lyd_node *)node, 0));
        } else if (!cam_anyxml && !pctx->first_leaflist && node->attr) {
            /* attributes printed later */
            pctx->first_leaflist = &node->node;
        }

    }
    if (last && (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) {
        json_print_array_close(pctx);
        LEVEL_PRINTED;
        if (cam_anyxml) {
            const struct lyd_node *cam_iter = &node->node;
            while (!cam_only_root(pctx, cam_iter) && cam_iter->prev->next && matching_node(cam_iter->prev, cam_iter)) {
                cam_iter = cam_iter->prev;
            }
            for ( ; cam_iter; cam_iter = cam_iter->next) {
                if (((const struct lyd_node_opaq *)cam_iter)->attr) {
                    LY_CHECK_RET(json_print_attributes(pctx, cam_iter, 0));
                    break;
                }
                if (cam_iter == &node->node) {
                    break;
                }
            }
        }
    }
]=])
replace_once([=[
    if (node->hints == LYD_HINT_DATA) {
        /* useless and confusing hints */
        hints = 0;
    } else {
        hints = node->hints;
    }

    if (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) {
        if (node->prev->next && matching_node(node->prev, &node->node)) {
            first = 0;
        }
        if (node->next && matching_node(&node->node, node->next)) {
            last = 0;
        }
    }
]=] [=[
    hints = cam_opaq_hints(node->parent, node);

    if (hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) {
        if (is_open_array(pctx, &node->node)) {
            first = 0;
        }
        if (!cam_only_root(pctx, &node->node) && node->next &&
                lyd_node_should_print(node->next, pctx->options) && matching_node(&node->node, node->next) &&
                (cam_opaq_hints(node->parent, (const struct lyd_node_opaq *)node->next) &
                (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST))) {
            last = 0;
        }
    }
]=])
replace_once([=[
/**
 * @brief Print leaf-list's metadata or opaque nodes attributes.
]=] [=[
/* Is only one of the nodes with the parent of this one printed? */
static ly_bool
cam_only_root(const struct jsonpr_ctx *pctx, const struct lyd_node *node)
{
    return !(pctx->options & LYD_PRINT_SIBLINGS) && (node->parent == pctx->root->parent);
}

/**
 * @brief Print leaf-list's metadata or opaque nodes attributes.
]=])
replace_once([=[
    const struct lyd_node *prev, *node, *iter;
    const struct lys_module *wd_mod = NULL, *iter_wdmod;
    const struct lyd_node_opaq *opaq = NULL;
]=] [=[
    const struct lyd_node *prev, *node, *iter;
    const struct lys_module *wd_mod = NULL, *iter_wdmod;
    const struct lyd_node_opaq *opaq = NULL;
    uint32_t cam_limit = UINT32_MAX, cam_printed = 0;
]=])
replace_once([=[
    if (node->schema) {
        LY_CHECK_RET(json_print_member(pctx, node, NULL, 1));
    } else {
        opaq = (struct lyd_node_opaq *)node;
        LY_CHECK_RET(json_print_member2(pctx, node->parent, opaq->format, &opaq->name, 1));
    }

    ly_print_(pctx->out, "[%s", (DO_FORMAT ? "\n" : ""));
    LEVEL_INC;
    LY_LIST_FOR(node, iter) {
        PRINT_COMMA;
        if (iter->schema && ((iter->flags]=] [=[
    if (node->schema) {
        LY_CHECK_RET(json_print_member(pctx, node, NULL, 1));
        if (cam_node_in_anyxml(lyd_parent(node))) {
            const char *cam_len_str = cam_find_ll_meta_len(node);
            if (cam_len_str) {
                uint32_t cam_total = 0, cam_highest = 0;
                uint32_t cam_stored = (uint32_t)strtoul(cam_len_str, NULL, 10);

                LY_LIST_FOR(node, iter) {
                    if (!matching_node(node, iter)) {
                        break;
                    } else if (cam_only_root(pctx, iter) ? (iter != pctx->root) : !lyd_node_should_print(iter, pctx->options)) {
                        continue;
                    }
                    cam_total++;
                    if ((iter->flags & LYD_DEFAULT) || ((pctx->options & LYD_PRINT_WD_ALL_TAG) && lyd_is_default(iter))) {
                        iter_wdmod = wd_mod;
                    } else {
                        iter_wdmod = NULL;
                    }
                    if (node_has_printable_meta(iter) || iter_wdmod) {
                        cam_highest = cam_total;
                    }
                }
                cam_limit = (cam_stored > cam_highest) ? cam_stored : cam_highest;
                if (cam_limit > cam_total) {
                    cam_limit = cam_total;
                }
            }
        }
    } else {
        opaq = (struct lyd_node_opaq *)node;
        LY_CHECK_RET(json_print_member2(pctx, node->parent, opaq->format, &opaq->name, 1));
    }

    if (cam_limit == 0) {
        ly_print_(pctx->out, "[]");
        LEVEL_PRINTED;
        return LY_SUCCESS;
    }

    ly_print_(pctx->out, "[%s", (DO_FORMAT ? "\n" : ""));
    LEVEL_INC;
    LY_LIST_FOR(node, iter) {
        if (!matching_node(node, iter)) {
            break;
        } else if (cam_only_root(pctx, iter) ? (iter != pctx->root) : !lyd_node_should_print(iter, pctx->options)) {
            continue;
        }
        if (cam_printed >= cam_limit) {
            break;
        }
        cam_printed++;
        PRINT_COMMA;
        if (iter->schema && ((iter->flags]=])
replace_once([=[
        LEVEL_PRINTED;
        if (!matching_node(iter, iter->next)) {
            break;
        }
    }
]=] [=[
        LEVEL_PRINTED;
    }
]=])
replace_once([=[
/**
 * @brief Print all the types of data node including its metadata.
]=] [=[
/* Print the metadata of a leaf-list after its last node. */
static LY_ERR
cam_finish_leaflist(struct jsonpr_ctx *pctx, const struct lyd_node *node)
{
    if (pctx->first_leaflist && (!matching_node(node->next, pctx->first_leaflist) || cam_only_root(pctx, node))) {
        LY_CHECK_RET(json_print_meta_attr_leaflist(pctx));
        pctx->first_leaflist = NULL;
    }
    return LY_SUCCESS;
}

/**
 * @brief Print all the types of data node including its metadata.
]=])
replace_once([=[
            json_print_array_close(pctx);
        }
        return LY_SUCCESS;
    }

    if (!node->schema) {
]=] [=[
            json_print_array_close(pctx);
            pctx->level_printed = pctx->level;
        }
        return cam_finish_leaflist(pctx, node);
    }

    if (!node->schema) {
]=])
replace_once([=[
    if (pctx->first_leaflist && !matching_node(node->next, pctx->first_leaflist)) {
        json_print_meta_attr_leaflist(pctx);
        pctx->first_leaflist = NULL;
    }

    return LY_SUCCESS;
]=] [=[
    return cam_finish_leaflist(pctx, node);
]=])
file(WRITE "${json}" "${source}")

# In JSON opaque and anyxml parsing:
# - preserve JSON null literals via CAM_OPAQ_NULL (0x00040000u) and opaque/nested anyxml JSON
#   arrays via CAM_OPAQ_RAW_JSON (0x00080000u) so arbitrary I-JSON arrays (empty, nested, mixed,
#   leading null, objects with literal "@") round-trip and merge as whole anyxml values
#   (RFC 7951 section 5.6, RFC 7952 section 5.2.3);
# - inside anyxml objects, preserve member names verbatim without splitting YANG prefixes or
#   interpreting "@" as metadata;
# - distinguish an empty leaf [null] from a leaf-list [[null]] before lydjson_create_opaq
#   mutates *status_inner_p;
# - record explicit RPC/action input vs output side on opaque children of an operation.
set(pjson "${directory}/parser_json.c")
file(SHA256 "${pjson}" digest)
if(NOT digest STREQUAL "68b62753d0abcacf7bc3f3ecb8e3f3c72798e3e6a9b456bc47999a0da034c148")
    message(FATAL_ERROR "Review the libyang JSON empty leaf-list opaque workaround for this version")
endif()
file(READ "${pjson}" source)
replace_once("#include \"plugins_exts.h\"\n" "#include \"plugins_exts.h\"\n#include \"plugins_exts/metadata.h\"\n#include \"plugins_internal.h\"\n")
# Track JSON parse order of schema-bound leaf-list instances so positional "@name" metadata
# attaches to the original JSON array positions even when the leaf-list is system-ordered
# (RFC 7952 section 5.2.4).
replace_once([=[
static void
lyd_json_ctx_free(struct lyd_ctx *lydctx)
{
    struct lyd_json_ctx *ctx = (struct lyd_json_ctx *)lydctx;

    if (lydctx) {
        lyd_ctx_free(lydctx);
        lyjson_ctx_free(ctx->jsonctx);
        free(ctx);
    }
}
]=] [=[
#include "printer_data.h"
#include "xpath.h"

ly_bool lyds_is_supported(const struct lyd_node *node);
int lyds_compare_single(struct lyd_node *node1, struct lyd_node *node2);

struct cam_seen_json_snode {
    uint64_t obj_id;
    const struct lysc_node *snode;
    ly_bool is_meta;
};

struct cam_json_ctx {
    struct lyd_json_ctx base;
    struct ly_set ll_nodes;
    uint32_t anyxml_depth;
    uint32_t in_meta_attr;
    struct cam_seen_json_snode *seen_snodes;
    uint32_t seen_snodes_used;
    uint32_t seen_snodes_cap;
};

static LY_ERR
cam_record_json_snode(struct lyd_json_ctx *lydctx, const struct lyd_node *parent, uint64_t obj_id,
        const struct lysc_node *snode, ly_bool is_meta)
{
    struct cam_json_ctx *cctx = (struct cam_json_ctx *)lydctx;
    uint32_t i;

    if (!obj_id || !snode) {
        return LY_SUCCESS;
    }
    for (i = cctx->seen_snodes_used; i > 0; --i) {
        const struct cam_seen_json_snode *e = &cctx->seen_snodes[i - 1];

        if ((e->obj_id == obj_id) && (e->snode == snode) && (e->is_meta == is_meta)) {
            LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON,
                    "Duplicate JSON object member for \"%s\".", snode->name);
            return LY_EVALID;
        }
    }
    if (cctx->seen_snodes_used == cctx->seen_snodes_cap) {
        uint32_t ncap = cctx->seen_snodes_cap ? (cctx->seen_snodes_cap * 2) : 16;
        struct cam_seen_json_snode *tmp = realloc(cctx->seen_snodes, ncap * sizeof *tmp);

        if (!tmp) {
            LOGMEM(lydctx->jsonctx->ctx);
            return LY_EMEM;
        }
        cctx->seen_snodes = tmp;
        cctx->seen_snodes_cap = ncap;
    }
    cctx->seen_snodes[cctx->seen_snodes_used].obj_id = obj_id;
    cctx->seen_snodes[cctx->seen_snodes_used].snode = snode;
    cctx->seen_snodes[cctx->seen_snodes_used].is_meta = is_meta;
    cctx->seen_snodes_used++;
    return LY_SUCCESS;
}

static struct lyd_node *
cam_find_json_leaflist_inst(const struct lyd_json_ctx *lydctx, const struct lyd_node *parent,
        const struct lysc_node *snode, uint64_t instance)
{
    const struct cam_json_ctx *cctx = (const struct cam_json_ctx *)lydctx;
    uint32_t i;
    uint64_t match = 0;

    for (i = 0; i < cctx->ll_nodes.count; ++i) {
        struct lyd_node *n = cctx->ll_nodes.dnodes[i];
        if ((n->parent == parent) && (n->schema == snode)) {
            if (++match == instance) {
                return n;
            }
        }
    }
    return NULL;
}

static void
lyd_json_ctx_free(struct lyd_ctx *lydctx)
{
    struct lyd_json_ctx *ctx = (struct lyd_json_ctx *)lydctx;

    if (lydctx) {
        free(((struct cam_json_ctx *)ctx)->seen_snodes);
        ly_set_erase(&((struct cam_json_ctx *)ctx)->ll_nodes, NULL);
        lyd_ctx_free(lydctx);
        lyjson_ctx_free(ctx->jsonctx);
        free(ctx);
    }
}
]=])
replace_once([=[
    /* init context */
    lydctx = calloc(1, sizeof *lydctx);
]=] [=[
    /* init context */
    lydctx = calloc(1, sizeof(struct cam_json_ctx));
]=])
replace_once([=[
            /* create terminal node */
            r = lyd_parser_create_term((struct lyd_ctx *)lydctx, snode, parent, lydctx->jsonctx->value,
                    (uint64_t)lydctx->jsonctx->value_len * 8, &lydctx->jsonctx->dynamic, LY_VALUE_JSON, NULL,
                    type_hints, node);
            LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);

            /* insert, needs LYD_EXT flag */
            if (ext) {
                (*node)->flags |= LYD_EXT;
            }
            r = lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
            LY_CHECK_ERR_GOTO(r, rc = r, cleanup);

            /* move JSON parser */
]=] [=[
            char *cam_orig_str = NULL;
            uint32_t cam_orig_len = 0;

            if ((*status == LYJSON_STRING) && cam_in_anyxml(lydctx, parent)) {
                cam_orig_len = lydctx->jsonctx->value_len;
                cam_orig_str = strndup(lydctx->jsonctx->value, cam_orig_len);
                LY_CHECK_ERR_GOTO(!cam_orig_str, LOGMEM(lydctx->jsonctx->ctx); rc = LY_EMEM, cleanup);
            }

            /* create terminal node */
            r = lyd_parser_create_term((struct lyd_ctx *)lydctx, snode, parent, lydctx->jsonctx->value,
                    (uint64_t)lydctx->jsonctx->value_len * 8, &lydctx->jsonctx->dynamic, LY_VALUE_JSON, NULL,
                    type_hints, node);
            if (r) {
                free(cam_orig_str);
            }
            LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);

            if (cam_orig_str) {
                const struct lyd_value *tv = &((struct lyd_node_term *)*node)->value;
                ly_bool dyn = 0, mismatch;
                const char *printed = LYSC_GET_TYPE_PLG(tv->realtype->plugin_ref)->print(
                        lydctx->jsonctx->ctx, tv, LY_VALUE_JSON, (void *)snode->module, &dyn, NULL);

                mismatch = !printed || ly_strncmp(printed, cam_orig_str, cam_orig_len);
                if (dyn) {
                    free((void *)printed);
                }
                if (mismatch) {
                    const struct lys_module *modyang = ly_ctx_get_module_implemented(lydctx->jsonctx->ctx, "yang");
                    ly_bool incomplete = 0;

                    r = lyd_create_meta(*node, NULL, modyang, "cam_json_raw", 12, cam_orig_str,
                            (uint64_t)cam_orig_len * 8, 1, 1, NULL, LY_VALUE_JSON, NULL, LYD_VALHINT_STRING,
                            (*node)->schema, NULL, 0, &incomplete);
                    free(cam_orig_str);
                    LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
                } else {
                    free(cam_orig_str);
                }
            }

            /* insert, needs LYD_EXT flag */
            if (ext) {
                (*node)->flags |= LYD_EXT;
            }
            if (cam_in_anyxml(lydctx, parent) && (snode->nodetype == LYS_LEAFLIST)) {
                lyd_insert_node(parent, first_p, *node, LYD_INSERT_NODE_LAST_BY_SCHEMA);
                if (!parent && first_p && *first_p) {
                    while ((*first_p)->prev->next) {
                        *first_p = (*first_p)->prev;
                    }
                }
            } else {
                r = lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
                LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
            }

            if ((snode->nodetype == LYS_LEAFLIST) && *node && ((*node)->schema == snode)) {
                r = ly_set_add(&((struct cam_json_ctx *)lydctx)->ll_nodes, *node, 1, NULL);
                LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
            }

            /* move JSON parser */
]=])
replace_once([=[
    struct lyd_node *prev = node;
    uint32_t instance = 0, val_hints;
    uint16_t nodetype;

    nodetype = node->schema ? node->schema->nodetype : LYS_CONTAINER;
]=] [=[
    struct lyd_node *prev = node, *ll_parent = node->parent;
    const struct lysc_node *ll_snode = node->schema;
    uint32_t instance = 0, val_hints;
    uint16_t nodetype;

    nodetype = node->schema ? node->schema->nodetype : LYS_CONTAINER;
]=])
replace_once([=[
next_entry:
        if (status == LYJSON_ARRAY_CLOSED) {
            /* no more metadata */
            goto cleanup;
        }

        /* move into the array/next item */
        LY_CHECK_GOTO(rc = lyjson_ctx_next(lydctx->jsonctx, &status), cleanup);
        instance++;
        LY_CHECK_GOTO((status != LYJSON_OBJECT) && (status != LYJSON_NULL), representation_error);

        if (!node || (node->schema != prev->schema)) {
            LOG_LOCSET(prev->schema);
            LOGVAL(lydctx->jsonctx->ctx, NULL, LYVE_REFERENCE, "Missing JSON data instance #%" PRIu32
                    " of %s:%s to be coupled with metadata.", instance, prev->schema->module->name, prev->schema->name);
            LOG_LOCBACK(1);
            rc = LY_EVALID;
            goto cleanup;
        }

        if (status == LYJSON_NULL) {
            /* continue with the next entry in the leaf-list array */
            prev = node;
            node = node->next;

            LY_CHECK_GOTO(rc = lyjson_ctx_next(lydctx->jsonctx, &status), cleanup);
            goto next_entry;
        }
        break;
]=] [=[
next_entry:
        if (status == LYJSON_ARRAY_CLOSED) {
            /* no more metadata */
            if (cam_in_anyxml(lydctx, ll_parent)) {
                rc = cam_record_ll_meta_len(ctx, cam_find_json_leaflist_inst(lydctx, ll_parent, ll_snode, 1), instance);
            }
            goto cleanup;
        }

        /* move into the array/next item */
        LY_CHECK_GOTO(rc = lyjson_ctx_next(lydctx->jsonctx, &status), cleanup);
        if (!instance && (status == LYJSON_ARRAY_CLOSED)) {
            if (cam_in_anyxml(lydctx, ll_parent)) {
                rc = cam_record_ll_meta_len(ctx, cam_find_json_leaflist_inst(lydctx, ll_parent, ll_snode, 1), 0);
            }
            goto cleanup;
        }
        instance++;
        LY_CHECK_GOTO((status != LYJSON_OBJECT) && (status != LYJSON_NULL), representation_error);

        node = cam_find_json_leaflist_inst(lydctx, ll_parent, ll_snode, instance);
        if (!node) {
            LOG_LOCSET(ll_snode);
            LOGVAL(lydctx->jsonctx->ctx, NULL, LYVE_REFERENCE, "Missing JSON data instance #%" PRIu32
                    " of %s:%s to be coupled with metadata.", instance, ll_snode->module->name, ll_snode->name);
            LOG_LOCBACK(1);
            rc = LY_EVALID;
            goto cleanup;
        }
        prev = node;

        if (status == LYJSON_NULL) {
            /* continue with the next entry in the leaf-list array */
            LY_CHECK_GOTO(rc = lyjson_ctx_next(lydctx->jsonctx, &status), cleanup);
            goto next_entry;
        }
        break;
]=])
replace_once([=[
    if (nodetype == LYS_LEAFLIST) {
        /* continue by processing another metadata object for the following
         * leaf-list instance since they are always instantiated in JSON array */
        prev = node;
        node = node->next;

        LY_CHECK_GOTO(rc = lyjson_ctx_next(lydctx->jsonctx, &status), cleanup);
        goto next_entry;
    }
]=] [=[
    if (nodetype == LYS_LEAFLIST) {
        /* continue by processing another metadata object for the following
         * leaf-list instance since they are always instantiated in JSON array */
        LY_CHECK_GOTO(rc = lyjson_ctx_next(lydctx->jsonctx, &status), cleanup);
        goto next_entry;
    }
]=])
replace_once([=[
                if (snode != node->schema) {
                    continue;
                }

                /* match */
                match++;
                if (match != instance) {
                    continue;
                }
]=] [=[
                if (snode != node->schema) {
                    continue;
                }

                if (snode->nodetype == LYS_LEAFLIST) {
                    node = cam_find_json_leaflist_inst(lydctx, (*first_p)->parent, snode, instance);
                    if (!node) {
                        break;
                    }
                    match = instance;
                    if (cam_in_anyxml(lydctx, (*first_p)->parent)) {
                        struct lyd_node *cam_first_ll = (instance == 1) ? node :
                                cam_find_json_leaflist_inst(lydctx, (*first_p)->parent, snode, 1);
                        ret = cam_record_ll_meta_len(lydctx->jsonctx->ctx, cam_first_ll,
                                (meta_container->hints & 0x00200000u) ? 0 : (uint32_t)instance);
                        LY_CHECK_GOTO(ret, cleanup);
                    }
                } else {
                    /* match */
                    match++;
                    if (match != instance) {
                        continue;
                    }
                }
]=])
replace_once([=[
cleanup:
    lydict_remove(lydctx->jsonctx->ctx, prev);
    return ret;
]=] [=[
cleanup:
    if (first_p && *first_p) {
        struct cam_json_ctx *cctx = (struct cam_json_ctx *)lydctx;
        struct lyd_node *done_parent = (*first_p)->parent;
        uint32_t idx = cctx->ll_nodes.count;

        while (idx--) {
            if (cctx->ll_nodes.dnodes[idx]->parent == done_parent) {
                ly_set_rm_index(&cctx->ll_nodes, idx, NULL);
            }
        }
    }
    lydict_remove(lydctx->jsonctx->ctx, prev);
    return ret;
]=])
replace_once([=[
static LY_ERR
lydjson_value_type_hint(struct lyd_json_ctx *lydctx, const struct lysc_node *snode, enum LYJSON_PARSER_STATUS *status_p,
]=] [=[
const struct lysc_node *cam_opaque_schema(const struct lyd_node *parent_trg, const struct lyd_node *src);
const struct lysc_node *cam_find_schema(const struct lysc_node *parent, const struct lys_module *mod, const char *name,
        uint32_t name_len, uint32_t options);

static ly_bool
cam_in_anyxml(const struct lyd_json_ctx *lydctx, const struct lyd_node *parent)
{
    const struct cam_json_ctx *cctx = (const struct cam_json_ctx *)lydctx;
    const struct lyd_node *p;
    const struct lysc_node *s;

    if (cctx->in_meta_attr) {
        return 0;
    }
    if (cctx->anyxml_depth) {
        return 1;
    }
    for (p = parent; p; p = lyd_parent(p)) {
        s = p->schema ? p->schema : cam_opaque_schema(lyd_parent(p), p);
        if (s && (s->nodetype == LYS_ANYXML)) {
            return 1;
        }
    }
    return lydctx->any_schema && (lydctx->any_schema->nodetype == LYS_ANYXML);
}

static ly_bool
cam_in_anydata_strict(const struct lyd_json_ctx *lydctx, const struct lyd_node *parent)
{
    const struct cam_json_ctx *cctx = (const struct cam_json_ctx *)lydctx;
    const struct lyd_node *p;

    if (cctx->in_meta_attr || cam_in_anyxml(lydctx, parent)) {
        return 0;
    }
    for (p = parent; p; p = lyd_parent(p)) {
        if (p->schema) {
            if (p->schema->nodetype == LYS_ANYXML) {
                return 0;
            }
            if (p->schema->nodetype == LYS_ANYDATA) {
                return 1;
            }
        }
    }
    return lydctx->any_schema && (lydctx->any_schema->nodetype == LYS_ANYDATA);
}

static LY_ERR
cam_create_empty_scalar_opaq(struct lyd_json_ctx *lydctx, const char *name, uint32_t name_len, const char *prefix,
        uint32_t prefix_len, struct lyd_node *parent, enum LYJSON_PARSER_STATUS *status_inner_p,
        struct lyd_node **node_p)
{
    const char *module_name = NULL;
    uint32_t module_name_len = 0, type_hint = LYD_VALHINT_EMPTY;

    LY_CHECK_RET(lyjson_ctx_next(lydctx->jsonctx, status_inner_p));
    if (*status_inner_p != LYJSON_NULL) {
        LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON, "Invalid JSON array element type %s in anydata.",
                lyjson_token2str(*status_inner_p));
        return LY_EVALID;
    }
    LY_CHECK_RET(lyjson_ctx_next(lydctx->jsonctx, status_inner_p));
    if (*status_inner_p != LYJSON_ARRAY_CLOSED) {
        LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON, "Invalid JSON array element in anydata.");
        return LY_EVALID;
    }
    if (!cam_in_anyxml(lydctx, parent)) {
        lydjson_get_node_prefix(parent, prefix, prefix_len, &module_name, &module_name_len);
        if (!module_name && !parent && lydctx->any_schema) {
            module_name = lydctx->any_schema->module->name;
            module_name_len = strlen(module_name);
        }
    }
    if (parent && parent->schema && (parent->schema->nodetype & (LYS_RPC | LYS_ACTION))) {
        if (lydctx->int_opts & LYD_INTOPT_REPLY) {
            type_hint |= 0x00020000u;
        } else if (lydctx->int_opts & (LYD_INTOPT_RPC | LYD_INTOPT_ACTION)) {
            type_hint |= 0x00010000u;
        }
    }
    return lyd_create_opaq(lydctx->jsonctx->ctx, name, name_len, prefix, prefix_len, module_name, module_name_len,
            "", 0, NULL, LY_VALUE_JSON, NULL, type_hint, node_p);
}

static ly_bool
cam_is_opaq_anyxml(const struct lyd_json_ctx *lydctx, const struct lyd_node *parent, const char *prefix,
        uint32_t prefix_len, const char *name, uint32_t name_len)
{
    const struct ly_ctx *ctx = lydctx->jsonctx->ctx;
    const struct lysc_node *sparent = NULL, *snode;
    const struct lys_module *mod = NULL;
    uint32_t getnext_opts = (lydctx->int_opts & LYD_INTOPT_REPLY) ? LYS_GETNEXT_OUTPUT : 0;

    if (cam_in_anyxml(lydctx, parent)) {
        return 1;
    }
    if (!name_len || (name[0] == '@')) {
        return 0;
    }
    if (parent) {
        sparent = parent->schema ? parent->schema : cam_opaque_schema(lyd_parent(parent), parent);
        if (!sparent) {
            return 0;
        }
    }
    if (prefix_len) {
        mod = ly_ctx_get_module_implemented2(ctx, prefix, prefix_len);
    } else if (sparent) {
        mod = sparent->module;
    }
    if (!mod) {
        return 0;
    }
    snode = cam_find_schema(sparent, mod, name, name_len, getnext_opts);
    return snode && (snode->nodetype == LYS_ANYXML);
}

static LY_ERR
cam_record_meta_json_raw(const struct ly_ctx *ctx, struct lyd_node *node, const struct lyd_meta *m,
        const char *orig_str, uint32_t orig_len)
{
    ly_bool dyn = 0, mismatch, incomplete = 0;
    const char *printed;
    const struct lys_module *modyang;
    char *entry = NULL;
    int n;
    LY_ERR r;

    if (!m) {
        return LY_SUCCESS;
    }
    printed = LYSC_GET_TYPE_PLG(m->value.realtype->plugin_ref)->print(ctx, &m->value, LY_VALUE_JSON, NULL, &dyn, NULL);
    mismatch = !printed || ly_strncmp(printed, orig_str, orig_len);
    if (dyn) {
        free((void *)printed);
    }
    if (!mismatch) {
        return LY_SUCCESS;
    }
    n = asprintf(&entry, "%s:%s|%.*s", m->annotation->module->name, m->name, (int)orig_len, orig_str);
    LY_CHECK_ERR_RET(n == -1, LOGMEM(ctx), LY_EMEM);
    modyang = ly_ctx_get_module_implemented(ctx, "yang");
    r = lyd_create_meta(node, NULL, modyang, "cam_meta_raw", 12, entry, (uint64_t)n * 8, 1, 1, NULL,
            LY_VALUE_JSON, NULL, LYD_VALHINT_STRING, node->schema, NULL, 0, &incomplete);
    free(entry);
    return r;
}

static LY_ERR
cam_record_ll_meta_len(const struct ly_ctx *ctx, struct lyd_node *first_ll, uint32_t meta_len)
{
    const struct lys_module *modyang;
    struct lyd_meta *m, *next;
    char buf[16];
    int n;
    ly_bool incomplete = 0;

    if (!first_ll || !first_ll->schema) {
        return LY_SUCCESS;
    }
    for (m = first_ll->meta; m; m = next) {
        next = m->next;
        if (!strcmp(m->annotation->module->name, "yang") && !strcmp(m->name, "cam_ll_meta_len")) {
            lyd_free_meta_single(m);
        }
    }
    n = snprintf(buf, sizeof buf, "%" PRIu32, meta_len);
    LY_CHECK_ERR_RET((n < 0) || ((size_t)n >= sizeof buf), LOGINT(ctx), LY_EINT);
    modyang = ly_ctx_get_module_implemented(ctx, "yang");
    return lyd_create_meta(first_ll, NULL, modyang, "cam_ll_meta_len", 15, buf, (uint64_t)n * 8, 1, 1, NULL,
            LY_VALUE_JSON, NULL, LYD_VALHINT_STRING, first_ll->schema, NULL, 0, &incomplete);
}

static LY_ERR
lydjson_value_type_hint(struct lyd_json_ctx *lydctx, const struct lysc_node *snode, enum LYJSON_PARSER_STATUS *status_p,
]=])
replace_once([=[
    } else if (*status_p == LYJSON_NULL) {
        *type_hint_p = 0;
    } else {
]=] [=[
    } else if (*status_p == LYJSON_NULL) {
        *type_hint_p = 0x00040000u;
    } else {
]=])
# Allow [null] empty/union-empty keys and non-key array/object members before keys in
# lydjson_check_list, and pass non-NULL "" (len 0) after [null] in lydjson_data_check_opaq.
replace_once([=[
                if (snode) {
                    /* we have the key, validate the value */
                    if ((status < LYJSON_NUMBER) || (status > LYJSON_NULL)) {
                        /* not a terminal */
                        rc = LY_ENOT;
                        goto cleanup;
                    }

                    rc = lydjson_value_type_hint(lydctx, snode, &status, &hints);
                    LY_CHECK_GOTO(rc, cleanup);
                    rc = ly_value_validate(NULL, snode, jsonctx->value, jsonctx->value_len * 8, LY_VALUE_JSON, NULL,
                            hints);
                    LY_CHECK_GOTO(rc, cleanup);

                    /* key with a valid value, remove from the set */
                    ly_set_rm_index(&key_set, i, NULL);
                }
]=] [=[
                if (snode) {
                    ly_bool was_array = (status == LYJSON_ARRAY);

                    /* we have the key, validate the value */
                    if (!was_array && ((status < LYJSON_NUMBER) || (status > LYJSON_NULL))) {
                        /* not a terminal */
                        rc = LY_ENOT;
                        goto cleanup;
                    }

                    rc = lydjson_value_type_hint(lydctx, snode, &status, &hints);
                    LY_CHECK_GOTO(rc, cleanup);
                    rc = ly_value_validate(NULL, snode, was_array ? "" : jsonctx->value,
                            was_array ? 0 : (uint64_t)jsonctx->value_len * 8, LY_VALUE_JSON, NULL, hints);
                    LY_CHECK_GOTO(rc, cleanup);

                    /* key with a valid value, remove from the set */
                    ly_set_rm_index(&key_set, i, NULL);
                } else if ((status == LYJSON_OBJECT) || (status == LYJSON_ARRAY)) {
                    /* skip non-key object/array value */
                    LY_CHECK_GOTO(rc = lydjson_data_skip(jsonctx), cleanup);
                }
]=])
replace_once([=[
        case LYS_LEAFLIST:
        case LYS_LEAF:
            prev_lo = ly_temp_log_options(&temp_lo);

            /* value may not be valid in which case we parse it as an opaque node */
            if (lydjson_value_type_hint(lydctx, snode, &status, type_hint_p)) {
                ret = LY_ENOT;
            }

            if (!ret && ly_value_validate(NULL, snode, jsonctx->value, jsonctx->value_len * 8, LY_VALUE_JSON, NULL,
                    *type_hint_p)) {
                ret = LY_ENOT;
            }
]=] [=[
        case LYS_LEAFLIST:
        case LYS_LEAF: {
            ly_bool was_array = (status == LYJSON_ARRAY);

            prev_lo = ly_temp_log_options(&temp_lo);

            /* value may not be valid in which case we parse it as an opaque node */
            if (lydjson_value_type_hint(lydctx, snode, &status, type_hint_p)) {
                ret = LY_ENOT;
            }

            if (!ret && ly_value_validate(NULL, snode, was_array ? "" : jsonctx->value,
                    was_array ? 0 : (uint64_t)jsonctx->value_len * 8, LY_VALUE_JSON, NULL, *type_hint_p)) {
                ret = LY_ENOT;
            }
            ly_temp_log_options(prev_lo);
            break;
        }
]=])
replace_once([=[
            ly_temp_log_options(prev_lo);
            break;
        case LYS_LIST:
]=] [=[
        case LYS_LIST:
]=])
replace_once([=[
    /* finish linking metadata */
    LY_LIST_FOR_SAFE(*first_p, next, attr) {
]=] [=[
    if (!first_p || !*first_p) {
        return LY_SUCCESS;
    }

    /* finish linking metadata */
    LY_LIST_FOR_SAFE(*first_p, next, attr) {
]=])
replace_once([=[
        if (attr->schema || (meta_container->name.name[0] != '@')) {
            /* not an opaq metadata node */
            continue;
        }
]=] [=[
        if (attr->schema || (meta_container->name.name[0] != '@') ||
                (cam_in_anyxml(lydctx, lyd_parent(*first_p)) && !(meta_container->hints & 0x00100000u))) {
            /* not an opaq metadata node (or literal '@' member inside anyxml) */
            continue;
        }
]=])
replace_once([=[
                if (((struct lyd_node_opaq *)node)->hints & LYD_NODEHINT_LIST) {
                    LOGVAL(lydctx->jsonctx->ctx, attr, LYVE_SYNTAX, "Metadata container references a sibling list node %s.",
                            ((struct lyd_node_opaq *)node)->name.name);
                    ret = LY_EVALID;
                    goto cleanup;
                }
]=] [=[
                if (((struct lyd_node_opaq *)node)->hints & LYD_NODEHINT_LIST) {
                    const struct lysc_node *cam_snode = cam_opaque_schema(node->parent, node);
                    if (!cam_snode || (cam_snode->nodetype != LYS_ANYXML)) {
                        LOGVAL(lydctx->jsonctx->ctx, attr, LYVE_SYNTAX, "Metadata container references a sibling list node %s.",
                                ((struct lyd_node_opaq *)node)->name.name);
                        ret = LY_EVALID;
                        goto cleanup;
                    }
                }
                if (cam_in_anydata_strict(lydctx, lyd_parent(*first_p))) {
                    const struct lyd_node_opaq *cam_no = (const struct lyd_node_opaq *)node;
                    ly_bool node_is_ll = (cam_no->hints & LYD_NODEHINT_LEAFLIST) != 0;
                    ly_bool meta_is_arr = (meta_container->hints & (LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST)) != 0;

                    if ((cam_no->hints & LYD_NODEHINT_CONTAINER) || cam_no->child) {
                        LOGVAL(lydctx->jsonctx->ctx, attr, LYVE_SYNTAX_JSON,
                                "Metadata container references a sibling container node %s in anydata.",
                                cam_no->name.name);
                        ret = LY_EVALID;
                        goto cleanup;
                    }
                    if (node_is_ll != meta_is_arr) {
                        LOGVAL(lydctx->jsonctx->ctx, attr, LYVE_SYNTAX_JSON,
                                "Metadata \"%s\" representation does not match its target in anydata.",
                                meta_container->name.name);
                        ret = LY_EVALID;
                        goto cleanup;
                    }
                }
]=])
replace_once([=[
    const char *value = NULL, *module_name;
    uint32_t value_len = 0, module_name_len = 0;
]=] [=[
    const char *value = NULL, *module_name = NULL;
    uint32_t value_len = 0, module_name_len = 0;
]=])
replace_once([=[
    /* get the module name */
    lydjson_get_node_prefix(parent, prefix, prefix_len, &module_name, &module_name_len);
    if (!module_name && !parent && lydctx->any_schema) {
        /* in an anyxml/anydata tree, parsing first node, use the previous any schema node */
        module_name = lydctx->any_schema->module->name;
        module_name_len = strlen(module_name);
    }

    /* create node */
    ret = lyd_create_opaq(lydctx->jsonctx->ctx, name, name_len, prefix, prefix_len, module_name, module_name_len, value,
            value_len, &dynamic, LY_VALUE_JSON, NULL, type_hint, node_p);
]=] [=[
    /* get the module name */
    if (!cam_in_anyxml(lydctx, parent)) {
        lydjson_get_node_prefix(parent, prefix, prefix_len, &module_name, &module_name_len);
        if (!module_name && !parent && lydctx->any_schema) {
            /* in an anyxml/anydata tree, parsing first node, use the previous any schema node */
            module_name = lydctx->any_schema->module->name;
            module_name_len = strlen(module_name);
        }
    }

    if (parent && parent->schema && (parent->schema->nodetype & (LYS_RPC | LYS_ACTION))) {
        if (lydctx->int_opts & LYD_INTOPT_REPLY) {
            type_hint |= 0x00020000u;
        } else if (lydctx->int_opts & (LYD_INTOPT_RPC | LYD_INTOPT_ACTION)) {
            type_hint |= 0x00010000u;
        }
    }

    if (((const struct cam_json_ctx *)lydctx)->in_meta_attr && name_len && (name[0] == '@')) {
        type_hint |= 0x00100000u;
    }

    /* create node */
    ret = lyd_create_opaq(lydctx->jsonctx->ctx, name, name_len, prefix, prefix_len, module_name, module_name_len, value,
            value_len, &dynamic, LY_VALUE_JSON, NULL, type_hint, node_p);
]=])
replace_once([=[
        /* try to find the instance */
        LY_LIST_FOR(parent ? lyd_child(parent) : *first_p, attr_node) {
]=] [=[
        /* try to find the instance */
        LY_LIST_FOR(parent ? lyd_child_any(parent) : *first_p, attr_node) {
]=])
replace_once([=[
        opaq_name = prefix ? prefix - 1 : name - 1;
        opaq_name_len = prefix ? prefix_len + name_len + 2 : name_len + 1;
        r = lydjson_ctx_next_parse_opaq(lydctx, opaq_name, opaq_name_len, NULL, 0, parent, status_p, first_p, node_p);
]=] [=[
        opaq_name = prefix ? prefix - 1 : name - 1;
        opaq_name_len = prefix ? prefix_len + name_len + 2 : name_len + 1;
        ((struct cam_json_ctx *)lydctx)->in_meta_attr++;
        r = lydjson_ctx_next_parse_opaq(lydctx, opaq_name, opaq_name_len, NULL, 0, parent, status_p, first_p, node_p);
        ((struct cam_json_ctx *)lydctx)->in_meta_attr--;
]=])
replace_once([=[
    if (*status_p == LYJSON_ARRAY) {
        /* move into the array */
        LY_CHECK_RET(lyjson_ctx_next(lydctx->jsonctx, &status_inner));
    } else {
]=] [=[
    if ((*status_p == LYJSON_ARRAY) && cam_is_opaq_anyxml(lydctx, parent, prefix, prefix_len, name, name_len)) {
        struct ly_in in_start;
        const char *end, *module_name = NULL;
        uint32_t module_name_len = 0, type_hint = 0x00080000u;
        char *val = NULL;
        ly_bool dynamic = 1;
        LY_ERR ret;

        in_start = *lydctx->jsonctx->in;
        LY_CHECK_RET(lydjson_data_skip(lydctx->jsonctx));
        end = lydctx->jsonctx->in->current;
        while ((end > in_start.current) && is_jsonws(end[-1])) {
            --end;
        }
        if (asprintf(&val, "[%.*s", (int)(end - in_start.current), in_start.current) == -1) {
            LOGMEM(lydctx->jsonctx->ctx);
            return LY_EMEM;
        }
        if (!cam_in_anyxml(lydctx, parent)) {
            lydjson_get_node_prefix(parent, prefix, prefix_len, &module_name, &module_name_len);
            if (!module_name && !parent && lydctx->any_schema) {
                module_name = lydctx->any_schema->module->name;
                module_name_len = strlen(module_name);
            }
            if (parent && parent->schema && (parent->schema->nodetype & (LYS_RPC | LYS_ACTION))) {
                if (lydctx->int_opts & LYD_INTOPT_REPLY) {
                    type_hint |= 0x00020000u;
                } else if (lydctx->int_opts & (LYD_INTOPT_RPC | LYD_INTOPT_ACTION)) {
                    type_hint |= 0x00010000u;
                }
            }
        }
        ret = lyd_create_opaq(lydctx->jsonctx->ctx, name, name_len, prefix, prefix_len, module_name, module_name_len,
                val, strlen(val), &dynamic, LY_VALUE_JSON, NULL, type_hint, node);
        if (dynamic) {
            free(val);
        }
        LY_CHECK_RET(ret);
        return lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
    }

    if (*status_p == LYJSON_ARRAY) {
        /* move into the array */
        LY_CHECK_RET(lyjson_ctx_next(lydctx->jsonctx, &status_inner));
        if ((status_inner == LYJSON_ARRAY_CLOSED) && ((const struct cam_json_ctx *)lydctx)->in_meta_attr &&
                ((const struct cam_json_ctx *)lydctx)->anyxml_depth) {
            LY_CHECK_RET(lyd_create_opaq(lydctx->jsonctx->ctx, name, name_len, prefix, prefix_len, NULL, 0, "", 0,
                    NULL, LY_VALUE_JSON, NULL, 0x00100000u | 0x00200000u, node));
            return lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
        }
    } else {
]=])
replace_once([=[
    uint32_t prev_parse_opts = lydctx->parse_opts, prev_int_opts = lydctx->int_opts;
    struct ly_in in_start;
]=] [=[
    uint32_t prev_parse_opts = lydctx->parse_opts, prev_int_opts = lydctx->int_opts;
    const struct lysc_node *prev_any_schema = lydctx->any_schema;
    ly_bool in_anyxml = 0;
    struct ly_in in_start;
]=])
replace_once([=[
    /* parse descendants */
    if (*status == LYJSON_OBJECT) {
        if (lydctx->parse_opts & LYD_PARSE_ANYDATA_STRICT) {
]=] [=[
    /* parse descendants */
    if (*status == LYJSON_OBJECT) {
        if (snode->nodetype == LYS_ANYXML) {
            in_anyxml = 1;
            ((struct cam_json_ctx *)lydctx)->anyxml_depth++;
        }
        if (in_anyxml || cam_in_anyxml(lydctx, parent)) {
            lydctx->parse_opts |= LYD_PARSE_ONLY;
        }
        if ((snode->nodetype != LYS_ANYXML) && !cam_in_anyxml(lydctx, parent) &&
                (lydctx->parse_opts & LYD_PARSE_ANYDATA_STRICT)) {
]=])
replace_once([=[
    lydctx->parse_opts = prev_parse_opts;
    lydctx->int_opts = prev_int_opts;
    lydctx->any_schema = NULL;
]=] [=[
    if (in_anyxml) {
        ((struct cam_json_ctx *)lydctx)->anyxml_depth--;
    }
    lydctx->parse_opts = prev_parse_opts;
    lydctx->int_opts = prev_int_opts;
    lydctx->any_schema = prev_any_schema;
]=])
replace_once([=[
static LY_ERR
lydjson_subtree_r(struct lyd_json_ctx *lydctx, struct lyd_node *parent, struct lyd_node **first_p, struct ly_set *parsed)
{
]=] [=[
static ly_bool
cam_anyxml_leaf_ok(struct lyd_json_ctx *lydctx, const struct lysc_node *snode, enum LYJSON_PARSER_STATUS *status_p,
        struct lyd_node **term_p)
{
    uint32_t hints = 0;
    ly_bool was_array = (*status_p == LYJSON_ARRAY);
    const char *val;
    uint32_t val_len;
    struct lyd_node *term = NULL;

    if (term_p) {
        *term_p = NULL;
    }
    if (*status_p == LYJSON_NULL) {
        return 0;
    }
    if (lydjson_value_type_hint(lydctx, snode, status_p, &hints)) {
        return 0;
    }
    if (was_array) {
        val = "";
        val_len = 0;
        *status_p = LYJSON_ARRAY_CLOSED;
    } else {
        val = lydctx->jsonctx->value;
        val_len = lydctx->jsonctx->value_len;
    }
    if (ly_value_validate(NULL, snode, val, (uint64_t)val_len * 8, LY_VALUE_JSON, NULL, hints)) {
        return 0;
    }
    if (term_p) {
        if (lyd_create_term(snode, NULL, val, (uint64_t)val_len * 8, 1, 1, NULL, LY_VALUE_JSON, NULL, hints,
                NULL, &term)) {
            return 0;
        }
        *term_p = term;
    }
    return 1;
}

static ly_bool
cam_anyxml_meta_obj_ok(struct lyd_json_ctx *lydctx, const struct lysc_node *ctx_snode, enum LYJSON_PARSER_STATUS *peek_p)
{
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    ly_bool ok = 0;

    if (*peek_p != LYJSON_OBJECT) {
        return 0;
    }
    if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
        goto cleanup;
    }
    if (*peek_p == LYJSON_OBJECT_CLOSED) {
        goto cleanup;
    }
    while (*peek_p != LYJSON_OBJECT_CLOSED) {
        char *raw, **tmp;
        uint32_t raw_len, aname_len, aprefix_len = 0, ahints = 0, aval_len;
        const char *aname, *aprefix = NULL, *aval;
        ly_bool ais_attr = 0, was_array, incomplete = 0;
        const struct lys_module *amod;
        struct lyd_meta *m2 = NULL;

        if (*peek_p != LYJSON_OBJECT_NAME) {
            goto cleanup;
        }
        raw_len = lydctx->jsonctx->value_len;
        if (!raw_len) {
            goto cleanup;
        }
        raw = strndup(lydctx->jsonctx->value, raw_len);
        if (!raw) {
            goto cleanup;
        }
        lydjson_parse_name(raw, raw_len, &aname, &aname_len, &aprefix, &aprefix_len, &ais_attr);
        if (!aname_len || !aprefix_len || ais_attr) {
            free(raw);
            goto cleanup;
        }
        amod = ly_ctx_get_module_implemented2(lydctx->jsonctx->ctx, aprefix, aprefix_len);
        if (!amod) {
            free(raw);
            goto cleanup;
        }
        for (i = 0; i < seen_count; ++i) {
            if (!strcmp(seen[i], raw)) {
                free(raw);
                goto cleanup;
            }
        }
        tmp = realloc(seen, (seen_count + 1) * sizeof *seen);
        if (!tmp) {
            free(raw);
            goto cleanup;
        }
        seen = tmp;
        seen[seen_count++] = raw;

        if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            goto cleanup;
        }
        was_array = (*peek_p == LYJSON_ARRAY);
        if (*peek_p == LYJSON_NULL) {
            goto cleanup;
        }
        if (lydjson_value_type_hint(lydctx, ctx_snode, peek_p, &ahints)) {
            goto cleanup;
        }
        if (was_array) {
            aval = "";
            aval_len = 0;
            *peek_p = LYJSON_ARRAY_CLOSED;
        } else {
            aval = lydctx->jsonctx->value;
            aval_len = lydctx->jsonctx->value_len;
        }
        if (lyd_create_meta(NULL, &m2, amod, aname, aname_len, aval, (uint64_t)aval_len * 8, 1, 0, NULL,
                LY_VALUE_JSON, NULL, ahints, ctx_snode, NULL, 0, &incomplete)) {
            goto cleanup;
        }
        lyd_free_meta_single(m2);

        if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            goto cleanup;
        }
        if (*peek_p == LYJSON_OBJECT_NEXT) {
            if (lyjson_ctx_next(lydctx->jsonctx, peek_p) || (*peek_p != LYJSON_OBJECT_NAME)) {
                goto cleanup;
            }
        } else if (*peek_p != LYJSON_OBJECT_CLOSED) {
            goto cleanup;
        }
    }
    ok = (seen_count > 0);

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return ok;
}

static ly_bool
cam_anyxml_meta_val_ok(struct lyd_json_ctx *lydctx, const struct lysc_node *target_snode,
        enum LYJSON_PARSER_STATUS *peek_p, uint32_t *count_p)
{
    if (count_p) {
        *count_p = 0;
    }
    if (target_snode->nodetype == LYS_LEAFLIST) {
        uint32_t cnt = 0;

        if ((*peek_p != LYJSON_ARRAY) || lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            return 0;
        }
        if (*peek_p == LYJSON_ARRAY_CLOSED) {
            return 1;
        }
        while (1) {
            if (*peek_p == LYJSON_NULL) {
                /* unannotated element placeholder */
            } else if (*peek_p == LYJSON_OBJECT) {
                if (!cam_anyxml_meta_obj_ok(lydctx, target_snode, peek_p)) {
                    return 0;
                }
            } else {
                return 0;
            }
            cnt++;
            if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
                return 0;
            }
            if (*peek_p == LYJSON_ARRAY_CLOSED) {
                if (count_p) {
                    *count_p = cnt;
                }
                return 1;
            }
            if ((*peek_p != LYJSON_ARRAY_NEXT) || lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
                return 0;
            }
        }
    }
    if (target_snode->nodetype & (LYS_LEAF | LYS_ANYXML | LYS_CONTAINER | LYS_LIST | LYS_ANYDATA)) {
        if (!cam_anyxml_meta_obj_ok(lydctx, target_snode, peek_p)) {
            return 0;
        }
        if (count_p) {
            *count_p = 1;
        }
        return 1;
    }
    return 0;
}

static ly_bool
cam_anyxml_list_entry_ok(struct lyd_json_ctx *lydctx, const struct lysc_node *snode, enum LYJSON_PARSER_STATUS *peek_p,
        struct lyd_node *list_entry)
{
    char **seen = NULL;
    uint32_t seen_count = 0, i;
    uint32_t getnext_opts = (lydctx->int_opts & LYD_INTOPT_REPLY) ? LYS_GETNEXT_OUTPUT : 0;
    ly_bool ok = 0;

    if (*peek_p != LYJSON_OBJECT) {
        return 0;
    }
    if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
        goto cleanup;
    }
    while (*peek_p != LYJSON_OBJECT_CLOSED) {
        char *mraw, **tmp;
        uint32_t mraw_len, cname_len, cprefix_len = 0;
        const char *cname, *cprefix = NULL;
        ly_bool cmeta = 0;
        const struct lysc_node *csnode = NULL;

        if (*peek_p != LYJSON_OBJECT_NAME) {
            goto cleanup;
        }
        mraw_len = lydctx->jsonctx->value_len;
        mraw = strndup(lydctx->jsonctx->value, mraw_len);
        if (!mraw) {
            goto cleanup;
        }
        for (i = 0; i < seen_count; ++i) {
            if (!strcmp(seen[i], mraw)) {
                free(mraw);
                goto cleanup;
            }
        }
        tmp = realloc(seen, (seen_count + 1) * sizeof *seen);
        if (!tmp) {
            free(mraw);
            goto cleanup;
        }
        seen = tmp;
        seen[seen_count++] = mraw;

        if (mraw_len && (mraw[0] != '@')) {
            lydjson_parse_name(mraw, mraw_len, &cname, &cname_len, &cprefix, &cprefix_len, &cmeta);
            if (!cmeta && cname_len && !cprefix_len) {
                csnode = cam_find_schema(snode, snode->module, cname, cname_len, getnext_opts);
            }
        }

        if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            goto cleanup;
        }
        if (list_entry && csnode && (csnode->flags & LYS_KEY)) {
            struct lyd_node *kterm = NULL;

            if (!cam_anyxml_leaf_ok(lydctx, csnode, peek_p, &kterm)) {
                goto cleanup;
            }
            lyd_insert_node(list_entry, NULL, kterm, LYD_INSERT_NODE_DEFAULT);
        } else if ((*peek_p == LYJSON_OBJECT) || (*peek_p == LYJSON_ARRAY)) {
            if (lydjson_data_skip(lydctx->jsonctx)) {
                goto cleanup;
            }
        }

        if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            goto cleanup;
        }
        if (*peek_p == LYJSON_OBJECT_NEXT) {
            if (lyjson_ctx_next(lydctx->jsonctx, peek_p) || (*peek_p != LYJSON_OBJECT_NAME)) {
                goto cleanup;
            }
        } else if (*peek_p != LYJSON_OBJECT_CLOSED) {
            goto cleanup;
        }
    }

    if (list_entry && !(snode->flags & LYS_KEYLESS)) {
        const struct lysc_node *skey;
        const struct lyd_node *knode = lyd_child(list_entry);

        for (skey = lysc_node_child(snode); skey && (skey->flags & LYS_KEY); skey = skey->next) {
            if (!knode || (knode->schema != skey)) {
                goto cleanup;
            }
            knode = knode->next;
        }
    }
    ok = 1;

cleanup:
    for (i = 0; i < seen_count; ++i) {
        free(seen[i]);
    }
    free(seen);
    return ok;
}

static ly_bool
cam_anyxml_snode_ok(struct lyd_json_ctx *lydctx, const struct lysc_node *snode, enum LYJSON_PARSER_STATUS *peek_p,
        uint32_t depth, ly_bool strict, uint32_t *count_p)
{
    if (count_p) {
        *count_p = 0;
    }
    if (depth > 32) {
        return 0;
    }
    switch (snode->nodetype) {
    case LYS_LEAF:
        return cam_anyxml_leaf_ok(lydctx, snode, peek_p, NULL);
    case LYS_CONTAINER:
        if (*peek_p != LYJSON_OBJECT) {
            return 0;
        }
        if (lydjson_data_skip(lydctx->jsonctx)) {
            return 0;
        }
        *peek_p = lyjson_ctx_status(lydctx->jsonctx);
        return 1;
    case LYS_ANYDATA:
        if (*peek_p != LYJSON_OBJECT) {
            return 0;
        }
        if (lydjson_data_skip(lydctx->jsonctx)) {
            return 0;
        }
        *peek_p = lyjson_ctx_status(lydctx->jsonctx);
        return 1;
    case LYS_ANYXML:
        if ((*peek_p == LYJSON_OBJECT) || (*peek_p == LYJSON_ARRAY)) {
            if (lydjson_data_skip(lydctx->jsonctx)) {
                return 0;
            }
            *peek_p = lyjson_ctx_status(lydctx->jsonctx);
            return 1;
        }
        return (*peek_p == LYJSON_NUMBER) || (*peek_p == LYJSON_STRING) || (*peek_p == LYJSON_FALSE) ||
                (*peek_p == LYJSON_TRUE) || (*peek_p == LYJSON_NULL);
    case LYS_LEAFLIST: {
        struct ly_set items = {0};
        struct lyd_node *cur_term = NULL;
        uint32_t cnt = 0, j;
        ly_bool ok = 0;

        if ((*peek_p != LYJSON_ARRAY) || lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            return 0;
        }
        if (*peek_p == LYJSON_ARRAY_CLOSED) {
            return strict;
        }
        while (1) {
            if (!cam_anyxml_leaf_ok(lydctx, snode, peek_p, (snode->flags & LYS_CONFIG_W) ? &cur_term : NULL)) {
                goto ll_cleanup;
            }
            if (cur_term) {
                for (j = 0; j < items.count; ++j) {
                    if (!lyd_compare_single(items.dnodes[j], cur_term, 0)) {
                        goto ll_cleanup;
                    }
                }
                if (ly_set_add(&items, cur_term, 1, NULL)) {
                    goto ll_cleanup;
                }
                cur_term = NULL;
            }
            cnt++;
            if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
                goto ll_cleanup;
            }
            if (*peek_p == LYJSON_ARRAY_CLOSED) {
                if (count_p) {
                    *count_p = cnt;
                }
                ok = 1;
                break;
            }
            if ((*peek_p != LYJSON_ARRAY_NEXT) || lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
                goto ll_cleanup;
            }
        }
ll_cleanup:
        for (j = 0; j < items.count; ++j) {
            lyd_free_tree(items.dnodes[j]);
        }
        ly_set_erase(&items, NULL);
        lyd_free_tree(cur_term);
        return ok;
    }
    case LYS_LIST: {
        struct ly_set entries = {0};
        struct lyd_node *cur_entry = NULL;
        uint32_t j;
        ly_bool ok = 0;

        if ((*peek_p != LYJSON_ARRAY) || lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
            return 0;
        }
        if (*peek_p == LYJSON_ARRAY_CLOSED) {
            return strict;
        }
        while (1) {
            if ((*peek_p != LYJSON_OBJECT) || lyd_create_inner(snode, &cur_entry)) {
                goto list_cleanup;
            }
            if (!cam_anyxml_list_entry_ok(lydctx, snode, peek_p, cur_entry)) {
                goto list_cleanup;
            }
            if (!(snode->flags & LYS_KEYLESS)) {
                for (j = 0; j < entries.count; ++j) {
                    if (!lyd_compare_single(entries.dnodes[j], cur_entry, 0)) {
                        goto list_cleanup;
                    }
                }
            }
            if (ly_set_add(&entries, cur_entry, 1, NULL)) {
                goto list_cleanup;
            }
            cur_entry = NULL;
            if (lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
                goto list_cleanup;
            }
            if (*peek_p == LYJSON_ARRAY_CLOSED) {
                ok = 1;
                break;
            }
            if ((*peek_p != LYJSON_ARRAY_NEXT) || lyjson_ctx_next(lydctx->jsonctx, peek_p)) {
                goto list_cleanup;
            }
        }
list_cleanup:
        for (j = 0; j < entries.count; ++j) {
            lyd_free_tree(entries.dnodes[j]);
        }
        ly_set_erase(&entries, NULL);
        lyd_free_tree(cur_entry);
        return ok;
    }
    default:
        return 0;
    }
}

static ly_bool
cam_anyxml_try_snode(struct lyd_json_ctx *lydctx, struct lyd_node *parent, const char *raw_name, uint32_t raw_name_len,
        const char **name_p, uint32_t *name_len_p, const char **prefix_p, uint32_t *prefix_len_p,
        const struct lysc_node **snode_p, struct lysc_ext_instance **ext_p)
{
    const char *cand_name, *cand_prefix = NULL;
    uint32_t cand_name_len, cand_prefix_len = 0, *prev_lo, temp_lo = 0;
    ly_bool cand_meta = 0, ok = 0;
    const struct lysc_node *cand_snode = NULL;
    struct lysc_ext_instance *cand_ext = NULL;
    const struct lyd_node *sib;
    enum LYJSON_PARSER_STATUS peek = 0;

    if (!raw_name_len || (raw_name[0] == '@') || !parent || !parent->schema) {
        return 0;
    }
    lydjson_parse_name(raw_name, raw_name_len, &cand_name, &cand_name_len, &cand_prefix, &cand_prefix_len, &cand_meta);
    if (!cand_name_len || cand_meta) {
        return 0;
    }
    if ((parent->schema->nodetype & (LYS_ANYXML | LYS_ANYDATA)) && !cand_prefix_len) {
        return 0;
    }
    prev_lo = ly_temp_log_options(&temp_lo);
    if (!lydjson_get_snode(lydctx, 0, cand_prefix, cand_prefix_len, cand_name, cand_name_len, parent, &cand_snode,
            &cand_ext) && cand_snode) {
        ly_bool prefix_ok = (parent->schema->nodetype & (LYS_ANYXML | LYS_ANYDATA)) ?
                (cand_prefix_len > 0) : ((cand_snode->module == parent->schema->module) == !cand_prefix_len);
        ly_bool conflict = 0;
        uint32_t prior_meta_count = 0, ll_count = 0;

        LY_LIST_FOR(lyd_child_any(parent), sib) {
            if (sib->schema == cand_snode) {
                conflict = 1;
                break;
            }
            if (!sib->schema) {
                const char *sn = LYD_NAME(sib);
                if (!ly_strncmp(sn, raw_name, raw_name_len)) {
                    conflict = 1;
                    break;
                }
                if ((sn[0] == '@') && !ly_strncmp(sn + 1, raw_name, raw_name_len)) {
                    if ((((const struct lyd_node_opaq *)sib)->hints & 0x00100000u) &&
                            ((cand_snode->nodetype & (LYS_LEAF | LYS_LEAFLIST)) ||
                            (cand_snode->nodetype == LYS_ANYXML))) {
                        prior_meta_count++;
                    }
                }
            }
        }
        if (prefix_ok && !conflict) {
            lyjson_ctx_backup(lydctx->jsonctx);
            if (!lyjson_ctx_next(lydctx->jsonctx, &peek) &&
                    cam_anyxml_snode_ok(lydctx, cand_snode, &peek, 0, 0, &ll_count)) {
                ok = 1;
                if (prior_meta_count) {
                    if (cand_snode->nodetype == LYS_LEAFLIST) {
                        if (prior_meta_count > ll_count) {
                            ok = 0;
                        }
                    } else if (prior_meta_count > 1) {
                        ok = 0;
                    }
                }
                if (ok && lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                    ok = 0;
                }
                while (ok && (peek == LYJSON_OBJECT_NEXT)) {
                    const char *sname;
                    uint32_t slen;

                    if (lyjson_ctx_next(lydctx->jsonctx, &peek) || (peek != LYJSON_OBJECT_NAME)) {
                        ok = 0;
                        break;
                    }
                    sname = lydctx->jsonctx->value;
                    slen = lydctx->jsonctx->value_len;
                    if ((slen == raw_name_len) && !strncmp(sname, raw_name, raw_name_len)) {
                        ok = 0;
                        break;
                    }
                    if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                        ok = 0;
                        break;
                    }
                    if (((peek == LYJSON_OBJECT) || (peek == LYJSON_ARRAY)) && lydjson_data_skip(lydctx->jsonctx)) {
                        ok = 0;
                        break;
                    }
                    if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                        ok = 0;
                        break;
                    }
                }
            }
            lyjson_ctx_restore(lydctx->jsonctx);
        }
    }
    ly_temp_log_options(prev_lo);
    if (!ok) {
        return 0;
    }
    *name_p = cand_name;
    *name_len_p = cand_name_len;
    *prefix_p = cand_prefix;
    *prefix_len_p = cand_prefix_len;
    *snode_p = cand_snode;
    *ext_p = cand_ext;
    return 1;
}

static ly_bool
cam_anyxml_try_meta(struct lyd_json_ctx *lydctx, struct lyd_node *parent, const char *raw_name, uint32_t raw_name_len,
        const char **name_p, uint32_t *name_len_p, const char **prefix_p, uint32_t *prefix_len_p,
        ly_bool *is_meta_p, const struct lysc_node **snode_p, struct lysc_ext_instance **ext_p)
{
    uint32_t *prev_lo, temp_lo = 0;
    enum LYJSON_PARSER_STATUS peek = 0;
    const struct lyd_node *sib;
    ly_bool ok = 0;

    if (!raw_name_len || (raw_name[0] != '@') || !parent || !parent->schema) {
        return 0;
    }
    if (raw_name_len == 1) {
        if (!((parent->schema->nodetype & (LYS_CONTAINER | LYS_LIST)) || (parent->schema->nodetype == LYS_ANYDATA)) ||
                parent->meta) {
            return 0;
        }
        LY_LIST_FOR(lyd_child_any(parent), sib) {
            if (!sib->schema && !strcmp(LYD_NAME(sib), "@")) {
                return 0;
            }
        }
        prev_lo = ly_temp_log_options(&temp_lo);
        lyjson_ctx_backup(lydctx->jsonctx);
        if (!lyjson_ctx_next(lydctx->jsonctx, &peek) && cam_anyxml_meta_val_ok(lydctx, parent->schema, &peek, NULL)) {
            ok = 1;
            if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                ok = 0;
            }
            while (ok && (peek == LYJSON_OBJECT_NEXT)) {
                if (lyjson_ctx_next(lydctx->jsonctx, &peek) || (peek != LYJSON_OBJECT_NAME)) {
                    ok = 0;
                    break;
                }
                if ((lydctx->jsonctx->value_len == 1) && (lydctx->jsonctx->value[0] == '@')) {
                    ok = 0;
                    break;
                }
                if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                    ok = 0;
                    break;
                }
                if (((peek == LYJSON_OBJECT) || (peek == LYJSON_ARRAY)) && lydjson_data_skip(lydctx->jsonctx)) {
                    ok = 0;
                    break;
                }
                if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                    ok = 0;
                    break;
                }
            }
        }
        lyjson_ctx_restore(lydctx->jsonctx);
        ly_temp_log_options(prev_lo);
        if (!ok) {
            return 0;
        }
        *name_p = raw_name + 1;
        *name_len_p = 0;
        *prefix_p = NULL;
        *prefix_len_p = 0;
        *is_meta_p = 1;
        *snode_p = NULL;
        *ext_p = NULL;
        return 1;
    }

    {
        const char *cand_name, *cand_prefix = NULL, *tname = raw_name + 1;
        uint32_t cand_name_len, cand_prefix_len = 0, tlen = raw_name_len - 1;
        ly_bool cand_meta = 0;
        const struct lysc_node *cand_snode = NULL;
        struct lysc_ext_instance *cand_ext = NULL;

        lydjson_parse_name(raw_name, raw_name_len, &cand_name, &cand_name_len, &cand_prefix, &cand_prefix_len, &cand_meta);
        if (!cand_meta || !cand_name_len) {
            return 0;
        }
        if ((parent->schema->nodetype & (LYS_ANYXML | LYS_ANYDATA)) && !cand_prefix_len) {
            return 0;
        }
        prev_lo = ly_temp_log_options(&temp_lo);
        if (!lydjson_get_snode(lydctx, 1, cand_prefix, cand_prefix_len, cand_name, cand_name_len, parent, &cand_snode,
                &cand_ext) && cand_snode &&
                ((cand_snode->nodetype & (LYS_LEAF | LYS_LEAFLIST)) || (cand_snode->nodetype == LYS_ANYXML))) {
            ly_bool prefix_ok = (parent->schema->nodetype & (LYS_ANYXML | LYS_ANYDATA)) ?
                    (cand_prefix_len > 0) : ((cand_snode->module == parent->schema->module) == !cand_prefix_len);
            ly_bool conflict = 0;
            uint32_t existing_count = 0;

            LY_LIST_FOR(lyd_child_any(parent), sib) {
                if (sib->schema == cand_snode) {
                    existing_count++;
                } else if (!sib->schema) {
                    const char *sn = LYD_NAME(sib);
                    if (!ly_strncmp(sn, raw_name, raw_name_len) || !ly_strncmp(sn, tname, tlen)) {
                        conflict = 1;
                        break;
                    }
                }
            }
            if (prefix_ok && !conflict) {
                uint32_t mcount = 0;

                lyjson_ctx_backup(lydctx->jsonctx);
                if (!lyjson_ctx_next(lydctx->jsonctx, &peek) &&
                        cam_anyxml_meta_val_ok(lydctx, cand_snode, &peek, &mcount)) {
                    ly_bool found_target = (existing_count > 0);
                    ok = 1;
                    if (existing_count && (cand_snode->nodetype == LYS_LEAFLIST) && (mcount > existing_count)) {
                        ok = 0;
                    }
                    if (ok && lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                        ok = 0;
                    }
                    while (ok && (peek == LYJSON_OBJECT_NEXT)) {
                        const char *sname;
                        uint32_t slen, ll_count = 0;

                        if (lyjson_ctx_next(lydctx->jsonctx, &peek) || (peek != LYJSON_OBJECT_NAME)) {
                            ok = 0;
                            break;
                        }
                        sname = lydctx->jsonctx->value;
                        slen = lydctx->jsonctx->value_len;
                        if ((slen == raw_name_len) && !strncmp(sname, raw_name, raw_name_len)) {
                            ok = 0;
                            break;
                        }
                        if ((slen == tlen) && !strncmp(sname, tname, tlen)) {
                            if (found_target || lyjson_ctx_next(lydctx->jsonctx, &peek) ||
                                    !cam_anyxml_snode_ok(lydctx, cand_snode, &peek, 0, 0, &ll_count) ||
                                    ((cand_snode->nodetype == LYS_LEAFLIST) && (mcount > ll_count))) {
                                ok = 0;
                                break;
                            }
                            found_target = 1;
                            if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                                ok = 0;
                                break;
                            }
                            continue;
                        }
                        if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                            ok = 0;
                            break;
                        }
                        if (((peek == LYJSON_OBJECT) || (peek == LYJSON_ARRAY)) && lydjson_data_skip(lydctx->jsonctx)) {
                            ok = 0;
                            break;
                        }
                        if (lyjson_ctx_next(lydctx->jsonctx, &peek)) {
                            ok = 0;
                            break;
                        }
                    }
                    if (!found_target) {
                        ok = 0;
                    }
                }
                lyjson_ctx_restore(lydctx->jsonctx);
            }
        }
        ly_temp_log_options(prev_lo);
        if (!ok) {
            return 0;
        }
        *name_p = cand_name;
        *name_len_p = cand_name_len;
        *prefix_p = cand_prefix;
        *prefix_len_p = cand_prefix_len;
        *is_meta_p = 1;
        *snode_p = cand_snode;
        *ext_p = cand_ext;
        return 1;
    }
}

static LY_ERR
lydjson_subtree_r(struct lyd_json_ctx *lydctx, struct lyd_node *parent, struct lyd_node **first_p, struct ly_set *parsed)
{
]=])
replace_once([=[
    /* process the node name */
    assert(status == LYJSON_OBJECT_NAME);
    lydjson_parse_name(lydctx->jsonctx->value, lydctx->jsonctx->value_len, &name, &name_len, &prefix, &prefix_len, &is_meta);
    lyjson_ctx_give_dynamic_value(lydctx->jsonctx, &value);

    if ((lydctx->int_opts & LYD_INTOPT_EVENTTIME) && !parent && !is_meta && name_len && !prefix_len &&
            !ly_strncmp("eventTime", name, name_len)) {
]=] [=[
    /* process the node name */
    assert(status == LYJSON_OBJECT_NAME);
    if (cam_in_anyxml(lydctx, parent)) {
        const char *raw_name = lydctx->jsonctx->value;
        uint32_t raw_name_len = lydctx->jsonctx->value_len;

        lyjson_ctx_give_dynamic_value(lydctx->jsonctx, &value);
        name = raw_name;
        name_len = raw_name_len;
        prefix = NULL;
        prefix_len = 0;
        is_meta = 0;
        if (!cam_anyxml_try_snode(lydctx, parent, raw_name, raw_name_len, &name, &name_len, &prefix, &prefix_len,
                &snode, &ext)) {
            cam_anyxml_try_meta(lydctx, parent, raw_name, raw_name_len, &name, &name_len, &prefix, &prefix_len,
                    &is_meta, &snode, &ext);
        }
    } else {
        lydjson_parse_name(lydctx->jsonctx->value, lydctx->jsonctx->value_len, &name, &name_len, &prefix, &prefix_len, &is_meta);
        lyjson_ctx_give_dynamic_value(lydctx->jsonctx, &value);
    }

    if ((lydctx->int_opts & LYD_INTOPT_EVENTTIME) && !parent && !is_meta && name_len && !prefix_len &&
            !ly_strncmp("eventTime", name, name_len)) {
]=])
replace_once([=[
        /* restore the parser options */
        lydctx->parse_opts = prev_opts;
        LY_CHECK_RET(r);
    } else {
        LY_CHECK_RET(lydjson_meta_attr(lydctx, attr_node));
    }
]=] [=[
        /* restore the parser options */
        lydctx->parse_opts = prev_opts;
        LY_CHECK_RET(r);
    } else {
        if (cam_in_anydata_strict(lydctx, parent) && !attr_node->schema && (name_len || prefix_len)) {
            const struct lyd_node_opaq *ao = (const struct lyd_node_opaq *)attr_node;

            if ((ao->hints & (LYD_NODEHINT_CONTAINER | LYD_NODEHINT_LIST)) || ao->child) {
                LOGVAL(lydctx->jsonctx->ctx, attr_node, LYVE_SYNTAX_JSON,
                        "Metadata \"@%.*s\" cannot reference a container or list node in anydata.",
                        (int)name_len, name);
                return LY_EVALID;
            }
            if (ao->hints & LYD_NODEHINT_LEAFLIST) {
                LOGVAL(lydctx->jsonctx->ctx, attr_node, LYVE_SYNTAX_JSON,
                        "Metadata for leaf-list \"%.*s\" must be a JSON array in anydata.",
                        (int)name_len, name);
                return LY_EVALID;
            }
        }
        LY_CHECK_RET(lydjson_meta_attr(lydctx, attr_node));
    }
]=])
replace_once([=[
    const struct ly_ctx *ctx = lydctx->jsonctx->ctx;
    char *value = NULL;

    assert(parent || first_p);
    assert((status == LYJSON_OBJECT) || (status == LYJSON_OBJECT_NEXT));

    r = lyjson_ctx_next(lydctx->jsonctx, &status);
    LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
]=] [=[
    const struct ly_ctx *ctx = lydctx->jsonctx->ctx;
    char *value = NULL;
    uint64_t cam_cur_obj_id = lyjson_ctx_obj_id(lydctx->jsonctx);

    assert(parent || first_p);
    assert((status == LYJSON_OBJECT) || (status == LYJSON_OBJECT_NEXT));

    r = lyjson_ctx_next(lydctx->jsonctx, &status);
    if ((r == LY_EVALID) && (lydctx->val_opts & LYD_VALIDATE_MULTI_ERROR) &&
            (lyjson_ctx_status(lydctx->jsonctx) == LYJSON_OBJECT_NAME)) {
        rc = r;
        if ((r = lydjson_data_skip(lydctx->jsonctx))) {
            rc = r;
            goto cleanup;
        }
        r = lyjson_ctx_next(lydctx->jsonctx, &status);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        goto cleanup;
    }
    LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
]=])
replace_once([=[
    if (is_meta) {
        /* parse as metadata */
        if (!name_len && !prefix_len && !parent) {
            LOGVAL(ctx, NULL, LYVE_SYNTAX_JSON,
                    "Invalid metadata format - \"@\" can be used only inside anydata, container or list entries.");
            r = LY_EVALID;
            LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);
        } else if (!name_len && !prefix_len) {
            /* parent's metadata without a name - use the schema from the parent */
            attr_node = parent;
            snode = attr_node->schema;
        }
        r = lydjson_parse_attribute(lydctx, attr_node, snode, name, name_len, prefix, prefix_len, parent, &status,
                first_p, &node);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
    } else if (!snode) {
]=] [=[
    if (is_meta) {
        /* parse as metadata */
        if (!name_len && !prefix_len && !parent) {
            LOGVAL(ctx, NULL, LYVE_SYNTAX_JSON,
                    "Invalid metadata format - \"@\" can be used only inside anydata, container or list entries.");
            r = LY_EVALID;
            LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);
        } else if (!name_len && !prefix_len) {
            /* parent's metadata without a name - use the schema from the parent */
            attr_node = parent;
            snode = attr_node->schema;
        }
        if (snode && !cam_in_anyxml(lydctx, parent)) {
            r = cam_record_json_snode(lydctx, parent, cam_cur_obj_id, snode, 1);
            if ((r == LY_EVALID) && (lydctx->val_opts & LYD_VALIDATE_MULTI_ERROR)) {
                rc = r;
                if ((r = lydjson_data_skip(lydctx->jsonctx))) {
                    rc = r;
                }
                r = lyjson_ctx_next(lydctx->jsonctx, &status);
                LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
                goto cleanup;
            }
            LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        }
        r = lydjson_parse_attribute(lydctx, attr_node, snode, name, name_len, prefix, prefix_len, parent, &status,
                first_p, &node);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
    } else if (!snode) {
]=])
replace_once([=[
    } else {
        /* parse as a standard lyd_node but it can still turn out to be an opaque node */

        /* move to the second item in the name/X pair */
        r = lyjson_ctx_next(lydctx->jsonctx, &status);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
]=] [=[
    } else {
        /* parse as a standard lyd_node but it can still turn out to be an opaque node */
        if (!cam_in_anyxml(lydctx, parent)) {
            r = cam_record_json_snode(lydctx, parent, cam_cur_obj_id, snode, 0);
            if ((r == LY_EVALID) && (lydctx->val_opts & LYD_VALIDATE_MULTI_ERROR)) {
                rc = r;
                if ((r = lydjson_data_skip(lydctx->jsonctx))) {
                    rc = r;
                }
                r = lyjson_ctx_next(lydctx->jsonctx, &status);
                LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
                goto cleanup;
            }
            LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        }

        /* move to the second item in the name/X pair */
        r = lyjson_ctx_next(lydctx->jsonctx, &status);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
]=])
replace_once([=[
    } else if (!is_meta || name_len || prefix_len) {
        /* get the schema node */
]=] [=[
    } else if (!cam_in_anyxml(lydctx, parent) && !((const struct cam_json_ctx *)lydctx)->in_meta_attr &&
            (!is_meta || name_len || prefix_len)) {
        /* get the schema node */
]=])
replace_once([=[
            /* opaq node cannot have an empty string as the name. */
            if (name_len == 0) {
                LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON, "JSON object member name cannot be a zero-length string.");
                r = LY_EVALID;
                LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);
            }
]=] [=[
            /* opaq node cannot have an empty string as the name outside anyxml. */
            if ((name_len == 0) && !cam_in_anyxml(lydctx, parent)) {
                LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON, "JSON object member name cannot be a zero-length string.");
                r = LY_EVALID;
                LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);
            }
            if (cam_in_anydata_strict(lydctx, parent) &&
                    (!cam_is_yang_ident_len(name, name_len) ||
                    (prefix && !cam_is_yang_ident_len(prefix, prefix_len)))) {
                LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON,
                        "Invalid YANG identifier \"%.*s\" in anydata.", (int)name_len, name);
                r = LY_EVALID;
                LY_DPARSER_ERR_GOTO(r, rc = r, lydctx, cleanup);
            }
]=])
replace_once([=[
    LY_ERR ret = LY_SUCCESS;

    LY_CHECK_GOTO(ret = lydjson_create_opaq(lydctx, name, name_len, prefix, prefix_len, parent, status_inner_p, node), cleanup);

    /* insert */
    ret = lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
    LY_CHECK_GOTO(ret, cleanup);

    if ((*status_p == LYJSON_ARRAY) && (*status_inner_p == LYJSON_NULL)) {
        /* special array null value */
        ((struct lyd_node_opaq *)*node)->hints |= LYD_VALHINT_EMPTY;

        /* must be the only item */
        LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
        if (*status_inner_p != LYJSON_ARRAY_CLOSED) {
            LOGVAL(lydctx->jsonctx->ctx, *node, LYVE_SYNTAX, "Array \"null\" member with another member.");
            ret = LY_EVALID;
            goto cleanup;
        }

        goto finish;
    }
]=] [=[
    LY_ERR ret = LY_SUCCESS;
    ly_bool is_empty_leaf = (*status_p == LYJSON_ARRAY) && (*status_inner_p == LYJSON_NULL);
    ly_bool in_anydata = cam_in_anydata_strict(lydctx, parent);
    int cam_arr_kind = 0;

    if (in_anydata && (*status_p == LYJSON_NULL)) {
        LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON, "Invalid JSON \"null\" value in anydata.");
        ret = LY_EVALID;
        goto cleanup;
    }
    if (in_anydata && (*status_p == LYJSON_ARRAY) && (*status_inner_p == LYJSON_ARRAY_CLOSED)) {
        LOGVAL(lydctx->jsonctx->ctx, parent, LYVE_SYNTAX_JSON, "Invalid JSON array in anydata.");
        ret = LY_EVALID;
        goto cleanup;
    }
    if (in_anydata && (*status_p == LYJSON_ARRAY) && (*status_inner_p == LYJSON_ARRAY)) {
        LY_CHECK_GOTO(ret = cam_create_empty_scalar_opaq(lydctx, name, name_len, prefix, prefix_len, parent,
                status_inner_p, node), cleanup);
        *status_inner_p = LYJSON_STRING;
    } else {
        LY_CHECK_GOTO(ret = lydjson_create_opaq(lydctx, name, name_len, prefix, prefix_len, parent, status_inner_p,
                node), cleanup);
    }

    /* insert */
    ret = lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
    LY_CHECK_GOTO(ret, cleanup);

    if (is_empty_leaf) {
        /* special [null] empty leaf, or an opaque anyxml array starting with null */
        LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
        if (*status_inner_p == LYJSON_ARRAY_CLOSED) {
            ((struct lyd_node_opaq *)*node)->hints =
                    (((struct lyd_node_opaq *)*node)->hints & ~0x00040000u) | LYD_VALHINT_EMPTY;
            goto finish;
        }
        if (*status_inner_p == LYJSON_ARRAY_NEXT) {
            const struct lysc_node *cam_snode = cam_opaque_schema(parent, *node);
            ly_bool cam_is_meta_arr = ((struct lyd_node_opaq *)*node)->name.name[0] == '@';
            if ((cam_snode && (cam_snode->nodetype == LYS_ANYXML)) || cam_is_meta_arr) {
                if (cam_is_meta_arr) {
                    ((struct lyd_node_opaq *)*node)->hints &= ~0x00040000u;
                } else {
                    ((struct lyd_node_opaq *)*node)->hints |= LYD_NODEHINT_LEAFLIST;
                }
                LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
                LY_CHECK_GOTO(ret = lydjson_create_opaq(lydctx, name, name_len, prefix, prefix_len, parent,
                        status_inner_p, node), cleanup);
                ret = lyd_parser_node_insert(parent, first_p, NULL, lydctx->parse_opts, *node);
                LY_CHECK_GOTO(ret, cleanup);
            } else {
                LOGVAL(lydctx->jsonctx->ctx, *node, LYVE_SYNTAX, "Array \"null\" member with another member.");
                ret = LY_EVALID;
                goto cleanup;
            }
        } else {
            LOGVAL(lydctx->jsonctx->ctx, *node, LYVE_SYNTAX, "Array \"null\" member with another member.");
            ret = LY_EVALID;
            goto cleanup;
        }
    }
]=])
replace_once([=[
    while (*status_p == LYJSON_ARRAY) {
        /* process another instance of the same node */
        if (*status_inner_p == LYJSON_OBJECT) {
            /* array with objects, list */
            ((struct lyd_node_opaq *)*node)->hints |= LYD_NODEHINT_LIST;

            /* but first process children of the object in the array */
            do {
                LY_CHECK_GOTO(ret = lydjson_subtree_r(lydctx, *node, lyd_node_child_p(*node), NULL), cleanup);
                *status_inner_p = lyjson_ctx_status(lydctx->jsonctx);
            } while (*status_inner_p == LYJSON_OBJECT_NEXT);
        } else {
            /* array with values, leaf-list */
            ((struct lyd_node_opaq *)*node)->hints |= LYD_NODEHINT_LEAFLIST;
        }

        LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
        if (*status_inner_p == LYJSON_ARRAY_CLOSED) {
            goto finish;
        }
        assert(*status_inner_p == LYJSON_ARRAY_NEXT);

        /* continue with the next instance */
        LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
        LY_CHECK_GOTO(ret = lydjson_create_opaq(lydctx, name, name_len, prefix, prefix_len, parent, status_inner_p, node),
                cleanup);
]=] [=[
    while (*status_p == LYJSON_ARRAY) {
        /* process another instance of the same node */
        if (*status_inner_p == LYJSON_OBJECT) {
            cam_arr_kind = 1;
            /* array with objects, list */
            ((struct lyd_node_opaq *)*node)->hints |= LYD_NODEHINT_LIST;

            /* but first process children of the object in the array */
            do {
                LY_CHECK_GOTO(ret = lydjson_subtree_r(lydctx, *node, lyd_node_child_p(*node), NULL), cleanup);
                *status_inner_p = lyjson_ctx_status(lydctx->jsonctx);
            } while (*status_inner_p == LYJSON_OBJECT_NEXT);
        } else {
            cam_arr_kind = 2;
            /* array with values, leaf-list */
            ((struct lyd_node_opaq *)*node)->hints |= LYD_NODEHINT_LEAFLIST;
        }

        LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
        if (*status_inner_p == LYJSON_ARRAY_CLOSED) {
            goto finish;
        }
        assert(*status_inner_p == LYJSON_ARRAY_NEXT);

        /* continue with the next instance */
        LY_CHECK_GOTO(ret = lyjson_ctx_next(lydctx->jsonctx, status_inner_p), cleanup);
        if (in_anydata && (*status_inner_p == LYJSON_ARRAY)) {
            if (cam_arr_kind == 1) {
                LOGVAL(lydctx->jsonctx->ctx, *node, LYVE_SYNTAX_JSON, "Invalid JSON array element in anydata.");
                ret = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(ret = cam_create_empty_scalar_opaq(lydctx, name, name_len, prefix, prefix_len, parent,
                    status_inner_p, node), cleanup);
            *status_inner_p = LYJSON_STRING;
        } else {
            if (in_anydata && ((*status_inner_p == LYJSON_NULL) ||
                    ((cam_arr_kind == 1) && (*status_inner_p != LYJSON_OBJECT)) ||
                    ((cam_arr_kind == 2) && (*status_inner_p == LYJSON_OBJECT)))) {
                LOGVAL(lydctx->jsonctx->ctx, *node, LYVE_SYNTAX_JSON, "Invalid JSON array element in anydata.");
                ret = LY_EVALID;
                goto cleanup;
            }
            LY_CHECK_GOTO(ret = lydjson_create_opaq(lydctx, name, name_len, prefix, prefix_len, parent, status_inner_p,
                    node), cleanup);
        }
]=])
# Preserve non-canonical JSON string spellings on RFC 7952 annotations inside anyxml
# (both when @name appears before data in lydjson_meta_finish and after data in lydjson_meta_attr).
replace_once([=[
                    mod = ly_ctx_get_module_implemented(lydctx->jsonctx->ctx, meta->name.prefix);
                    if (mod) {
                        ret = lyd_parser_create_meta((struct lyd_ctx *)lydctx, node, NULL, mod, meta->name.name,
                                strlen(meta->name.name), meta->value, ly_strlen(meta->value) * 8, NULL, LY_VALUE_JSON,
                                NULL, meta->hints, node->schema, node);
                        LY_CHECK_GOTO(ret, cleanup);
                    } else if (lydctx->parse_opts & LYD_PARSE_STRICT) {
]=] [=[
                    mod = ly_ctx_get_module_implemented(lydctx->jsonctx->ctx, meta->name.prefix);
                    if (mod) {
                        struct lyd_meta *cam_created = NULL;

                        ret = lyd_parser_create_meta((struct lyd_ctx *)lydctx, node, &cam_created, mod, meta->name.name,
                                strlen(meta->name.name), meta->value, ly_strlen(meta->value) * 8, NULL, LY_VALUE_JSON,
                                NULL, meta->hints, node->schema, node);
                        LY_CHECK_GOTO(ret, cleanup);
                        if (cam_in_anyxml(lydctx, lyd_parent(node)) && (meta->hints & LYD_VALHINT_STRING) && meta->value) {
                            ret = cam_record_meta_json_raw(lydctx->jsonctx->ctx, node, cam_created, meta->value,
                                    strlen(meta->value));
                            LY_CHECK_GOTO(ret, cleanup);
                        }
                    } else if (lydctx->parse_opts & LYD_PARSE_STRICT) {
]=])
replace_once([=[
        if (node->schema) {
            /* create metadata */
            rc = lyd_parser_create_meta((struct lyd_ctx *)lydctx, node, NULL, mod, name, name_len,
                    lydctx->jsonctx->value, lydctx->jsonctx->value_len * 8, &lydctx->jsonctx->dynamic, LY_VALUE_JSON,
                    NULL, val_hints, node->schema, node);
            LY_CHECK_GOTO(rc, cleanup);
]=] [=[
        if (node->schema) {
            char *cam_orig_str = NULL;
            uint32_t cam_orig_len = 0;
            struct lyd_meta *cam_created = NULL;

            if ((status == LYJSON_STRING) && cam_in_anyxml(lydctx, lyd_parent(node))) {
                cam_orig_len = lydctx->jsonctx->value_len;
                cam_orig_str = strndup(lydctx->jsonctx->value, cam_orig_len);
                LY_CHECK_ERR_GOTO(!cam_orig_str, LOGMEM(lydctx->jsonctx->ctx); rc = LY_EMEM, cleanup);
            }

            /* create metadata */
            rc = lyd_parser_create_meta((struct lyd_ctx *)lydctx, node, &cam_created, mod, name, name_len,
                    lydctx->jsonctx->value, lydctx->jsonctx->value_len * 8, &lydctx->jsonctx->dynamic, LY_VALUE_JSON,
                    NULL, val_hints, node->schema, node);
            if (rc) {
                free(cam_orig_str);
            }
            LY_CHECK_GOTO(rc, cleanup);
            if (cam_orig_str) {
                rc = cam_record_meta_json_raw(lydctx->jsonctx->ctx, node, cam_created, cam_orig_str, cam_orig_len);
                free(cam_orig_str);
                LY_CHECK_GOTO(rc, cleanup);
            }
]=])
replace_once([=[
LY_ERR
lyd_parse_json(const struct ly_ctx *ctx, struct lyd_node *parent, const struct lysc_node *schema,
]=] [=[
void
cam_mark_target_meta_opaq(struct lyd_node *first)
{
    struct lyd_node *node;

    for (node = first; node; node = node->next) {
        if (!node->schema) {
            struct lyd_node_opaq *o = (struct lyd_node_opaq *)node;

            if (o->name.name && (o->name.name[0] == '@')) {
                o->hints |= 0x01000000u;
            }
            cam_mark_target_meta_opaq(o->child);
        } else {
            cam_mark_target_meta_opaq(lyd_child_any(node));
        }
    }
}

static void
cam_clear_target_meta_opaq(struct lyd_node *first)
{
    struct lyd_node *node;

    for (node = first; node; node = node->next) {
        if (!node->schema) {
            struct lyd_node_opaq *o = (struct lyd_node_opaq *)node;

            o->hints &= ~0x01000000u;
            cam_clear_target_meta_opaq(o->child);
        } else {
            cam_clear_target_meta_opaq(lyd_child_any(node));
        }
    }
}

static LY_ERR
cam_promote_anyxml_meta_ex(struct lyd_node *target, ly_bool use_target_bit)
{
    const struct ly_ctx *ctx;
    const struct lysc_node *snode;
    const struct lyd_node *parent;
    struct lyd_node *first_sib, *it, *first_ll = NULL, *meta_opaq = NULL;
    struct lyd_node **ll_items = NULL;
    struct lyd_meta **saved_metas = NULL, *saved_single = NULL, *m;
    const struct lyd_node_opaq *mo;
    const char *mod_name, *sname;
    size_t mod_len, sname_len;
    ly_bool need_prefix, opaq_wins;
    uint32_t ll_total = 0, meta_matches = 0, mcount = 0, *prev_lo, temp_lo = 0, k;
    char *printed_obj = NULL;
    struct ly_in *in = NULL;
    struct lyd_json_ctx *lydctx = NULL;
    enum LYJSON_PARSER_STATUS status = 0, peek = 0;
    LY_ERR rc = LY_SUCCESS;

    if (!target || !target->schema || !(parent = lyd_parent(target))) {
        return LY_SUCCESS;
    }
    snode = target->schema;
    if (!((snode->nodetype & (LYS_LEAF | LYS_LEAFLIST)) || (snode->nodetype == LYS_ANYXML))) {
        return LY_SUCCESS;
    }
    first_sib = lyd_first_sibling(target);
    if (cam_has_opaque(first_sib, snode)) {
        return LY_SUCCESS;
    }
    if (snode->nodetype == LYS_LEAFLIST) {
        LY_LIST_FOR(first_sib, it) {
            if ((it->schema == snode) && !(it->flags & LYD_DEFAULT)) {
                if (!first_ll) {
                    first_ll = it;
                }
                ll_total++;
            }
        }
        if (!first_ll) {
            return LY_SUCCESS;
        }
    } else if (target->flags & LYD_DEFAULT) {
        return LY_SUCCESS;
    }

    mod_name = snode->module->name;
    sname = snode->name;
    mod_len = strlen(mod_name);
    sname_len = strlen(sname);
    need_prefix = !parent->schema || (parent->schema->nodetype == LYS_ANYXML) ||
            ((parent->schema->nodetype == LYS_ANYDATA) && cam_tree_in_anyxml(parent)) ||
            (snode->module != parent->schema->module);
    LY_LIST_FOR(first_sib, it) {
        const char *n;
        if (it->schema) {
            continue;
        }
        n = LYD_NAME(it);
        if (!n || (n[0] != '@')) {
            continue;
        }
        if (need_prefix) {
            if (!strncmp(n + 1, mod_name, mod_len) && (n[1 + mod_len] == ':') &&
                    !strncmp(n + 1 + mod_len + 1, sname, sname_len) && !n[1 + mod_len + 1 + sname_len]) {
                meta_opaq = it;
                meta_matches++;
            }
        } else if (!strncmp(n + 1, sname, sname_len) && !n[1 + sname_len]) {
            meta_opaq = it;
            meta_matches++;
        }
    }
    if (meta_matches != 1) {
        return LY_SUCCESS;
    }

    mo = (const struct lyd_node_opaq *)meta_opaq;
    if (snode->nodetype == LYS_LEAFLIST) {
        if (!((mo->hints & 0x00080000u) && mo->value) && !(mo->hints & 0x00200000u)) {
            return LY_SUCCESS;
        }
    } else {
        if (!mo->child || (mo->hints & 0x00080000u)) {
            return LY_SUCCESS;
        }
    }
    opaq_wins = use_target_bit ? ((mo->hints & 0x01000000u) != 0) : 1;

    ctx = LYD_CTX(target);
    prev_lo = ly_temp_log_options(&temp_lo);
    if (lyd_print_mem(&printed_obj, meta_opaq, LYD_JSON, LYD_PRINT_SHRINK) || !printed_obj ||
            ly_in_new_memory(printed_obj, &in) ||
            lyd_parse_json_init(ctx, NULL, in, LYD_PARSE_ONLY | LYD_PARSE_STRICT, 0, &status, &lydctx) ||
            (status != LYJSON_OBJECT) ||
            lyjson_ctx_next(lydctx->jsonctx, &status) ||
            (status != LYJSON_OBJECT_NAME)) {
        ly_temp_log_options(prev_lo);
        goto cleanup;
    }

    lyjson_ctx_backup(lydctx->jsonctx);
    if (lyjson_ctx_next(lydctx->jsonctx, &peek) ||
            !cam_anyxml_meta_val_ok(lydctx, snode, &peek, &mcount) ||
            ((snode->nodetype == LYS_LEAFLIST) && (mcount > ll_total))) {
        lyjson_ctx_restore(lydctx->jsonctx);
        ly_temp_log_options(prev_lo);
        goto cleanup;
    }
    lyjson_ctx_restore(lydctx->jsonctx);
    ly_temp_log_options(prev_lo);

    ((struct cam_json_ctx *)lydctx)->anyxml_depth = cam_tree_in_anyxml(parent) ? 1 : 0;
    if (snode->nodetype == LYS_LEAFLIST) {
        ll_items = calloc(ll_total, sizeof *ll_items);
        saved_metas = calloc(ll_total, sizeof *saved_metas);
        if (!ll_items || !saved_metas) {
            LOGMEM(ctx);
            rc = LY_EMEM;
            goto cleanup;
        }
        k = 0;
        LY_LIST_FOR(first_sib, it) {
            if ((it->schema == snode) && !(it->flags & LYD_DEFAULT)) {
                ll_items[k] = it;
                saved_metas[k] = it->meta;
                it->meta = NULL;
                LY_CHECK_GOTO(rc = ly_set_add(&((struct cam_json_ctx *)lydctx)->ll_nodes, it, 1, NULL), restore_ll);
                k++;
            }
        }
        rc = lydjson_meta_attr(lydctx, first_ll);
        if (rc) {
restore_ll:
            for (k = 0; k < ll_total; ++k) {
                if (ll_items[k]) {
                    lyd_free_meta_siblings(ll_items[k]->meta);
                    ll_items[k]->meta = saved_metas[k];
                    saved_metas[k] = NULL;
                }
            }
            goto cleanup;
        }
        for (k = 0; k < ll_total; ++k) {
            if (saved_metas[k]) {
                struct lyd_node holder = {0};

                holder.schema = ll_items[k]->schema;
                holder.prev = &holder;
                if (opaq_wins) {
                    holder.meta = ll_items[k]->meta;
                    ll_items[k]->meta = saved_metas[k];
                    for (m = ll_items[k]->meta; m; m = m->next) {
                        m->parent = ll_items[k];
                    }
                } else {
                    holder.meta = saved_metas[k];
                }
                saved_metas[k] = NULL;
                for (m = holder.meta; m; m = m->next) {
                    m->parent = &holder;
                }
                rc = cam_reconcile_node_annotations(ll_items[k], &holder);
                lyd_free_meta_siblings(holder.meta);
                LY_CHECK_GOTO(rc, cleanup);
            }
            if (cam_node_has_printable_meta(ll_items[k])) {
                cam_mark_new(ll_items[k]);
            }
        }
    } else {
        saved_single = target->meta;
        target->meta = NULL;
        rc = lydjson_meta_attr(lydctx, target);
        if (rc) {
            lyd_free_meta_siblings(target->meta);
            target->meta = saved_single;
            goto cleanup;
        }
        if (saved_single) {
            struct lyd_node holder = {0};

            holder.schema = target->schema;
            holder.prev = &holder;
            if (opaq_wins) {
                holder.meta = target->meta;
                target->meta = saved_single;
                for (m = target->meta; m; m = m->next) {
                    m->parent = target;
                }
            } else {
                holder.meta = saved_single;
            }
            for (m = holder.meta; m; m = m->next) {
                m->parent = &holder;
            }
            rc = cam_reconcile_node_annotations(target, &holder);
            lyd_free_meta_siblings(holder.meta);
            LY_CHECK_GOTO(rc, cleanup);
        }
        cam_mark_new(target);
    }
    lyd_free_tree(meta_opaq);

cleanup:
    free(ll_items);
    free(saved_metas);
    lyd_json_ctx_free((struct lyd_ctx *)lydctx);
    ly_in_free(in, 0);
    free(printed_obj);
    return rc;
}

LY_ERR
cam_promote_anyxml_meta(struct lyd_node *target)
{
    return cam_promote_anyxml_meta_ex(target, 0);
}

static LY_ERR
cam_promote_tree_meta_r(struct lyd_node *first)
{
    struct lyd_node *node;

    for (node = first; node; node = node->next) {
        if (!node->schema) {
            continue;
        }
        if ((node->schema->nodetype & (LYS_LEAF | LYS_LEAFLIST)) || (node->schema->nodetype == LYS_ANYXML)) {
            LY_CHECK_RET(cam_promote_anyxml_meta_ex(node, 1));
        }
        LY_CHECK_RET(cam_promote_tree_meta_r(lyd_child_any(node)));
    }
    return LY_SUCCESS;
}

LY_ERR
cam_promote_tree_meta(struct lyd_node *first)
{
    LY_ERR rc = cam_promote_tree_meta_r(first);

    cam_clear_target_meta_opaq(first);
    return rc;
}

LY_ERR
lyd_parse_json(const struct ly_ctx *ctx, struct lyd_node *parent, const struct lysc_node *schema,
]=])
file(WRITE "${pjson}" "${source}")

# Record explicit RPC/action input vs output side on XML opaque children of an operation.
set(pxml "${directory}/parser_xml.c")
file(SHA256 "${pxml}" digest)
if(NOT digest STREQUAL "4e49c23bb79b8b5511c5cc85690c9798de4355000963e6a23423c5e0b11f1654")
    message(FATAL_ERROR "Review the libyang XML opaque side workaround for this version")
endif()
file(READ "${pxml}" source)
replace_once([=[
    if (xmlctx->ws_only) {
        /* create empty node first */
        r = lyd_create_any(snode, NULL, NULL, 0, 1, 0, node);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        datatree_val = 1;
]=] [=[
    if (xmlctx->ws_only) {
        /* create empty node first */
        r = lyd_create_any(snode, NULL, NULL, (snode->nodetype == LYS_ANYDATA) ? 0x00800000u : 0, 1, 0, node);
        LY_CHECK_ERR_GOTO(r, rc = r, cleanup);
        datatree_val = 1;
]=])
replace_once([=[
    /* create the node without value */
    rc = lyd_create_opaq(xmlctx->ctx, name, name_len, prefix, prefix_len, ns_uri, ns_uri ? strlen(ns_uri) : 0, NULL, 0,
            NULL, format, NULL, hints, node);
]=] [=[
    if (parent && parent->schema && (parent->schema->nodetype & (LYS_RPC | LYS_ACTION))) {
        if (lydctx->int_opts & LYD_INTOPT_REPLY) {
            hints |= 0x00020000u;
        } else if (lydctx->int_opts & (LYD_INTOPT_RPC | LYD_INTOPT_ACTION)) {
            hints |= 0x00010000u;
        }
    }

    /* create the node without value */
    rc = lyd_create_opaq(xmlctx->ctx, name, name_len, prefix, prefix_len, ns_uri, ns_uri ? strlen(ns_uri) : 0, NULL, 0,
            NULL, format, NULL, hints, node);
]=])
file(WRITE "${pxml}" "${source}")

# Reject XML serialization of opaque JSON nodes whose member names are not valid XML NCNames
# (e.g. "@", "", "one\"two", unbound prefixes) or that carry raw JSON arrays.
set(prxml "${directory}/printer_xml.c")
file(SHA256 "${prxml}" digest)
if(NOT digest STREQUAL "1bc469ec1ade44f505cada6a5afbe91b2c2fdea77feb411bd6014a6b91bc4dfc")
    message(FATAL_ERROR "Review the libyang XML opaque name check workaround for this version")
endif()
file(READ "${prxml}" source)
replace_once([=[
static LY_ERR
xml_print_opaq_open(struct xmlpr_ctx *pctx, const struct lyd_node_opaq *node)
{
    /* print node name */
    ly_print_(pctx->out, "%*s<%s", INDENT, node->name.name);
]=] [=[
const struct lysc_node *cam_anyxml_opaq_snode(const struct lyd_node *opaq);
ly_bool cam_is_empty_json_array_opaq(const struct lyd_node *node);

static ly_bool
cam_is_xml_ncname(const char *s)
{
    const char *p = s;
    uint32_t c, parsed;

    if (!p || !*p) {
        return 0;
    }
    if (ly_getutf8(&p, &c, &parsed) || !is_xmlqnamestartchar(c)) {
        return 0;
    }
    while (*p) {
        if (ly_getutf8(&p, &c, &parsed) || !is_xmlqnamechar(c)) {
            return 0;
        }
    }
    return 1;
}

static LY_ERR
xml_print_opaq_open(struct xmlpr_ctx *pctx, const struct lyd_node_opaq *node)
{
    if ((node->hints & 0x00080000u) || !cam_is_xml_ncname(node->name.name)) {
        LOGERR(pctx->ctx, LY_EVALID, "JSON node \"%s\" cannot be serialized as XML.", node->name.name);
        return LY_EVALID;
    }

    /* print node name */
    ly_print_(pctx->out, "%*s<%s", INDENT, node->name.name);
]=])
replace_once([=[
static LY_ERR
xml_print_opaq(struct xmlpr_ctx *pctx, const struct lyd_node_opaq *node)
{
    LY_ERR ret;
    struct lyd_node *child;

    LY_CHECK_RET(xml_print_opaq_open(pctx, node));
]=] [=[
static LY_ERR
xml_print_opaq(struct xmlpr_ctx *pctx, const struct lyd_node_opaq *node)
{
    LY_ERR ret;
    struct lyd_node *child;

    if (cam_is_empty_json_array_opaq(&node->node)) {
        const struct lysc_node *cam_snode = cam_anyxml_opaq_snode(&node->node);
        if (cam_snode && (cam_snode->nodetype & (LYS_LEAFLIST | LYS_LIST))) {
            return LY_SUCCESS;
        }
        if (node->name.name && (node->name.name[0] == '@') && node->name.name[1]) {
            const struct lyd_node *cam_sib;

            LY_LIST_FOR(lyd_first_sibling(&node->node), cam_sib) {
                if (cam_is_empty_json_array_opaq(cam_sib) &&
                        !strcmp(LYD_NAME(cam_sib), node->name.name + 1)) {
                    cam_snode = cam_anyxml_opaq_snode(cam_sib);
                    if (cam_snode && (cam_snode->nodetype == LYS_LEAFLIST)) {
                        return LY_SUCCESS;
                    }
                }
            }
        }
    }

    LY_CHECK_RET(xml_print_opaq_open(pctx, node));
]=])
replace_once([=[
LY_ERR
xml_print_data(struct ly_out *out, const struct lyd_node *root, uint32_t options)
{
    const struct lyd_node *node;
    struct xmlpr_ctx pctx = {0};

    if (!root) {
        if ((out->type == LY_OUT_MEMORY) || (out->type == LY_OUT_CALLBACK)) {
            ly_print_(out, "");
        }
        goto finish;
    }

    pctx.out = out;
    pctx.level = 0;
    pctx.options = options;
    pctx.ctx = LYD_CTX(root);

    /* content */
    LY_LIST_FOR(root, node) {
        LY_CHECK_RET(xml_print_node(&pctx, node));
        if (!(options & LYD_PRINT_SIBLINGS)) {
            break;
        }
    }

finish:
    assert(!pctx.prefix.count && !pctx.ns.count);
    ly_set_erase(&pctx.prefix, NULL);
    ly_set_erase(&pctx.ns, NULL);
    ly_print_flush(out);
    return LY_SUCCESS;
}
]=] [=[
LY_ERR
xml_print_data(struct ly_out *out, const struct lyd_node *root, uint32_t options)
{
    LY_ERR ret = LY_SUCCESS;
    const struct lyd_node *node;
    struct xmlpr_ctx pctx = {0};

    if (!root) {
        if ((out->type == LY_OUT_MEMORY) || (out->type == LY_OUT_CALLBACK)) {
            ly_print_(out, "");
        }
        goto finish;
    }

    pctx.out = out;
    pctx.level = 0;
    pctx.options = options;
    pctx.ctx = LYD_CTX(root);

    /* content */
    LY_LIST_FOR(root, node) {
        LY_CHECK_GOTO(ret = xml_print_node(&pctx, node), finish);
        if (!(options & LYD_PRINT_SIBLINGS)) {
            break;
        }
    }

finish:
    assert(!pctx.prefix.count && !pctx.ns.count);
    ly_set_erase(&pctx.prefix, NULL);
    ly_set_erase(&pctx.ns, NULL);
    if (!ret) {
        ly_print_flush(out);
    }
    return ret;
}
]=])
file(WRITE "${prxml}" "${source}")

# Free partial output buffer when lyd_print_mem fails.
set(prdata "${directory}/printer_data.c")
file(SHA256 "${prdata}" digest)
if(NOT digest STREQUAL "b2f5900e3864ddb0cb4a471fd5fc87929237a5fc0e873c84dcdc17b5c13216a0")
    message(FATAL_ERROR "Review the libyang lyd_print_mem cleanup workaround for this version")
endif()
file(READ "${prdata}" source)
replace_once([=[
    LY_CHECK_RET(ly_out_new_memory(strp, 0, &out));
    ret = lyd_print_(out, root, format, options);
    ly_out_free(out, NULL, 0);
    return ret;
]=] [=[
    LY_CHECK_RET(ly_out_new_memory(strp, 0, &out));
    ret = lyd_print_(out, root, format, options);
    ly_out_free(out, NULL, ret ? 1 : 0);
    if (ret) {
        *strp = NULL;
    }
    return ret;
]=])
file(WRITE "${prdata}" "${source}")

# Enforce I-JSON unique decoded object member names (RFC 7493 section 2.3, RFC 7951 section 2)
# and expose per-object IDs across lyjson_ctx_backup/restore.
set(jsonhdr "${directory}/json.h")
file(SHA256 "${jsonhdr}" digest)
if(NOT digest STREQUAL "73d2459e3de63cdaebfb7a64acff040bc821943075d3223595d7da661a1fae18")
    message(FATAL_ERROR "Review the libyang JSON header workaround for this version")
endif()
file(READ "${jsonhdr}" source)
replace_once([=[
struct lyjson_ctx {
    const struct ly_ctx *ctx;
    struct ly_in *in;       /* input structure */

    struct ly_set status;   /* stack of ::LYJSON_PARSER_STATUS values corresponding to the JSON items being processed */

    const char *value;      /* ::LYJSON_STRING, ::LYJSON_NUMBER, ::LYJSON_OBJECT_NAME */
    uint32_t value_len;     /* ::LYJSON_STRING, ::LYJSON_NUMBER, ::LYJSON_OBJECT_NAME */
    ly_bool dynamic;        /* ::LYJSON_STRING, ::LYJSON_NUMBER, ::LYJSON_OBJECT_NAME */

    struct {
        enum LYJSON_PARSER_STATUS status;
        uint32_t status_count;
        const char *value;
        uint32_t value_len;
        ly_bool dynamic;
        const char *input;
    } backup;
};
]=] [=[
struct cam_json_member {
    uint64_t obj_id;
    char *name;
    uint32_t len;
};

struct lyjson_ctx {
    const struct ly_ctx *ctx;
    struct ly_in *in;       /* input structure */

    struct ly_set status;   /* stack of ::LYJSON_PARSER_STATUS values corresponding to the JSON items being processed */

    const char *value;      /* ::LYJSON_STRING, ::LYJSON_NUMBER, ::LYJSON_OBJECT_NAME */
    uint32_t value_len;     /* ::LYJSON_STRING, ::LYJSON_NUMBER, ::LYJSON_OBJECT_NAME */
    ly_bool dynamic;        /* ::LYJSON_STRING, ::LYJSON_NUMBER, ::LYJSON_OBJECT_NAME */

    uint64_t cam_next_obj_id;
    uint64_t *cam_obj_ids;
    uint32_t cam_obj_ids_cap;
    struct cam_json_member *cam_members;
    uint32_t cam_members_used;
    uint32_t cam_members_cap;

    struct {
        enum LYJSON_PARSER_STATUS status;
        uint32_t status_count;
        const char *value;
        uint32_t value_len;
        ly_bool dynamic;
        const char *input;
        uint64_t *cam_obj_ids;
        uint32_t cam_obj_ids_count;
        uint32_t cam_members_used;
        ly_bool cam_has_backup;
    } backup;
};

uint64_t lyjson_ctx_obj_id(const struct lyjson_ctx *jsonctx);
]=])
file(WRITE "${jsonhdr}" "${source}")

# Decode UTF-16 surrogate pairs (\uD800..\uDBFF\uDC00..\uDFFF) in JSON strings (RFC 8259 section 7)
# and reject duplicate decoded JSON object member names (RFC 7493 section 2.3).
set(jsonlex "${directory}/json.c")
file(SHA256 "${jsonlex}" digest)
if(NOT digest STREQUAL "12d7ecaa22bdac121fe2ab48b04defea525d87bcb9101aeef9fcbcd61ae0706b")
    message(FATAL_ERROR "Review the libyang JSON surrogate pair workaround for this version")
endif()
file(READ "${jsonlex}" source)
replace_once([=[
                    value = (LY_BASE_HEX * value) + u;
                }
                break;
            default:
]=] [=[
                    value = (LY_BASE_HEX * value) + u;
                }
                if ((value >= 0xd800) && (value <= 0xdbff) && (in[offset + 4] == '\\') && (in[offset + 5] == 'u')) {
                    uint32_t lo = 0;
                    uint8_t j;

                    for (j = 0; j < 4; j++) {
                        unsigned char ch = (unsigned char)in[offset + 6 + j];
                        if (!isxdigit(ch)) {
                            break;
                        } else if (isdigit(ch)) {
                            u = ch - '0';
                        } else if (ch > 'F') {
                            u = LY_BASE_DEC + (ch - 'a');
                        } else {
                            u = LY_BASE_DEC + (ch - 'A');
                        }
                        lo = (LY_BASE_HEX * lo) + u;
                    }
                    if ((j == 4) && (lo >= 0xdc00) && (lo <= 0xdfff)) {
                        value = 0x10000u + ((value - 0xd800u) << 10) + (lo - 0xdc00u);
                        i = 10;
                    }
                }
                break;
            default:
]=])
replace_once([=[
static LY_ERR
lyjson_next_object_name(struct lyjson_ctx *jsonctx)
{
    switch (*jsonctx->in->current) {
    case '\0':
        /* EOF */
        LOGVAL(jsonctx->ctx, NULL, LY_VCODE_EOF);
        return LY_EVALID;

    case '"':
        /* object name */
        ly_in_skip(jsonctx->in, 1);
        LY_CHECK_RET(lyjson_string(jsonctx));
        lyjson_skip_ws(jsonctx);

        if (*jsonctx->in->current != ':') {
            LOGVAL(jsonctx->ctx, NULL, LY_VCODE_INSTREXP, LY_VCODE_INSTREXP_len(jsonctx->in->current), jsonctx->in->current,
                    "a JSON value name-separator ':'");
            return LY_EVALID;
        }
        ly_in_skip(jsonctx->in, 1);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT_NAME);
        break;

    case '}':
        /* object end */
        ly_in_skip(jsonctx->in, 1);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT_CLOSED);
        break;
]=] [=[
uint64_t
lyjson_ctx_obj_id(const struct lyjson_ctx *jsonctx)
{
    uint32_t i;

    if (!jsonctx || !jsonctx->cam_obj_ids) {
        return 0;
    }
    for (i = jsonctx->status.count; i > 0; --i) {
        if ((enum LYJSON_PARSER_STATUS)(uintptr_t)jsonctx->status.objs[i - 1] == LYJSON_OBJECT) {
            return (i - 1 < jsonctx->cam_obj_ids_cap) ? jsonctx->cam_obj_ids[i - 1] : 0;
        }
    }
    return 0;
}

static LY_ERR
cam_json_open_obj(struct lyjson_ctx *jsonctx)
{
    uint32_t idx = jsonctx->status.count - 1;

    if (idx >= jsonctx->cam_obj_ids_cap) {
        uint32_t ncap = jsonctx->cam_obj_ids_cap ? (jsonctx->cam_obj_ids_cap * 2) : 16;
        uint64_t *tmp;

        while (ncap <= idx) {
            ncap *= 2;
        }
        tmp = realloc(jsonctx->cam_obj_ids, ncap * sizeof *tmp);
        if (!tmp) {
            LOGMEM(jsonctx->ctx);
            return LY_EMEM;
        }
        memset(tmp + jsonctx->cam_obj_ids_cap, 0, (ncap - jsonctx->cam_obj_ids_cap) * sizeof *tmp);
        jsonctx->cam_obj_ids = tmp;
        jsonctx->cam_obj_ids_cap = ncap;
    }
    jsonctx->cam_obj_ids[idx] = ++jsonctx->cam_next_obj_id;
    return LY_SUCCESS;
}

static void
cam_json_close_obj(struct lyjson_ctx *jsonctx)
{
    uint64_t obj_id = lyjson_ctx_obj_id(jsonctx);
    uint32_t floor = jsonctx->backup.cam_has_backup ? jsonctx->backup.cam_members_used : 0;

    if (!obj_id) {
        return;
    }
    while ((jsonctx->cam_members_used > floor) &&
            (jsonctx->cam_members[jsonctx->cam_members_used - 1].obj_id >= obj_id)) {
        free(jsonctx->cam_members[--jsonctx->cam_members_used].name);
    }
}

static LY_ERR
cam_json_record_member(struct lyjson_ctx *jsonctx)
{
    uint64_t obj_id = lyjson_ctx_obj_id(jsonctx);
    uint32_t i;
    char *copy;

    if (!obj_id) {
        return LY_SUCCESS;
    }
    for (i = jsonctx->cam_members_used; i > 0; --i) {
        const struct cam_json_member *m = &jsonctx->cam_members[i - 1];

        if (m->obj_id < obj_id) {
            break;
        }
        if ((m->obj_id == obj_id) && (m->len == jsonctx->value_len) &&
                (!jsonctx->value_len || !memcmp(m->name, jsonctx->value, jsonctx->value_len))) {
            LOGVAL(jsonctx->ctx, NULL, LYVE_SYNTAX_JSON, "Duplicate JSON object member name \"%.*s\".",
                    (int)jsonctx->value_len, jsonctx->value ? jsonctx->value : "");
            return LY_EVALID;
        }
    }
    if (jsonctx->cam_members_used == jsonctx->cam_members_cap) {
        uint32_t ncap = jsonctx->cam_members_cap ? (jsonctx->cam_members_cap * 2) : 16;
        struct cam_json_member *tmp = realloc(jsonctx->cam_members, ncap * sizeof *tmp);

        if (!tmp) {
            LOGMEM(jsonctx->ctx);
            return LY_EMEM;
        }
        jsonctx->cam_members = tmp;
        jsonctx->cam_members_cap = ncap;
    }
    copy = malloc(jsonctx->value_len + 1);
    if (!copy) {
        LOGMEM(jsonctx->ctx);
        return LY_EMEM;
    }
    if (jsonctx->value_len) {
        memcpy(copy, jsonctx->value, jsonctx->value_len);
    }
    copy[jsonctx->value_len] = '\0';
    jsonctx->cam_members[jsonctx->cam_members_used].obj_id = obj_id;
    jsonctx->cam_members[jsonctx->cam_members_used].name = copy;
    jsonctx->cam_members[jsonctx->cam_members_used].len = jsonctx->value_len;
    jsonctx->cam_members_used++;
    return LY_SUCCESS;
}

static LY_ERR
lyjson_next_object_name(struct lyjson_ctx *jsonctx)
{
    switch (*jsonctx->in->current) {
    case '\0':
        /* EOF */
        LOGVAL(jsonctx->ctx, NULL, LY_VCODE_EOF);
        return LY_EVALID;

    case '"':
        /* object name */
        ly_in_skip(jsonctx->in, 1);
        LY_CHECK_RET(lyjson_string(jsonctx));
        lyjson_skip_ws(jsonctx);

        if (*jsonctx->in->current != ':') {
            LOGVAL(jsonctx->ctx, NULL, LY_VCODE_INSTREXP, LY_VCODE_INSTREXP_len(jsonctx->in->current), jsonctx->in->current,
                    "a JSON value name-separator ':'");
            return LY_EVALID;
        }
        ly_in_skip(jsonctx->in, 1);
        lyjson_skip_ws(jsonctx);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT_NAME);
        LY_CHECK_RET(cam_json_record_member(jsonctx));
        break;

    case '}':
        /* object end */
        ly_in_skip(jsonctx->in, 1);
        cam_json_close_obj(jsonctx);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT_CLOSED);
        break;
]=])
replace_once([=[
    case '{':
        /* object */
        ly_in_skip(jsonctx->in, 1);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT);
        break;
]=] [=[
    case '{':
        /* object */
        ly_in_skip(jsonctx->in, 1);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT);
        LY_CHECK_RET(cam_json_open_obj(jsonctx));
        break;
]=])
replace_once([=[
    case '}':
        /* object end */
        ly_in_skip(jsonctx->in, 1);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT_CLOSED);
        break;
]=] [=[
    case '}':
        /* object end */
        ly_in_skip(jsonctx->in, 1);
        cam_json_close_obj(jsonctx);
        LYJSON_STATUS_PUSH_RET(jsonctx, LYJSON_OBJECT_CLOSED);
        break;
]=])
replace_once([=[
void
lyjson_ctx_backup(struct lyjson_ctx *jsonctx)
{
    if (jsonctx->backup.dynamic) {
        free((char *)jsonctx->backup.value);
    }
    jsonctx->backup.status = lyjson_ctx_status(jsonctx);
    jsonctx->backup.status_count = jsonctx->status.count;
    jsonctx->backup.value = jsonctx->value;
    jsonctx->backup.value_len = jsonctx->value_len;
    jsonctx->backup.input = jsonctx->in->current;
    jsonctx->backup.dynamic = jsonctx->dynamic;
    jsonctx->dynamic = 0;
}

void
lyjson_ctx_restore(struct lyjson_ctx *jsonctx)
{
    if (jsonctx->dynamic) {
        free((char *)jsonctx->value);
    }
    jsonctx->status.count = jsonctx->backup.status_count;
    jsonctx->status.objs[jsonctx->backup.status_count - 1] = (void *)jsonctx->backup.status;
    jsonctx->value = jsonctx->backup.value;
    jsonctx->value_len = jsonctx->backup.value_len;
    jsonctx->in->current = jsonctx->backup.input;
    jsonctx->dynamic = jsonctx->backup.dynamic;
    jsonctx->backup.dynamic = 0;
}

void
lyjson_ctx_free(struct lyjson_ctx *jsonctx)
{
    if (!jsonctx) {
        return;
    }

    ly_log_location_revert(0, 0, 1);

    if (jsonctx->dynamic) {
        free((char *)jsonctx->value);
    }
    if (jsonctx->backup.dynamic) {
        free((char *)jsonctx->backup.value);
    }

    ly_set_erase(&jsonctx->status, NULL);

    free(jsonctx);
}
]=] [=[
void
lyjson_ctx_backup(struct lyjson_ctx *jsonctx)
{
    if (jsonctx->backup.dynamic) {
        free((char *)jsonctx->backup.value);
    }
    free(jsonctx->backup.cam_obj_ids);
    jsonctx->backup.cam_obj_ids = NULL;
    jsonctx->backup.cam_obj_ids_count = 0;
    if (jsonctx->status.count && jsonctx->cam_obj_ids) {
        uint32_t n = (jsonctx->status.count < jsonctx->cam_obj_ids_cap) ?
                jsonctx->status.count : jsonctx->cam_obj_ids_cap;

        jsonctx->backup.cam_obj_ids = malloc(n * sizeof *jsonctx->backup.cam_obj_ids);
        if (jsonctx->backup.cam_obj_ids) {
            memcpy(jsonctx->backup.cam_obj_ids, jsonctx->cam_obj_ids, n * sizeof *jsonctx->backup.cam_obj_ids);
            jsonctx->backup.cam_obj_ids_count = n;
        }
    }
    jsonctx->backup.cam_members_used = jsonctx->cam_members_used;
    jsonctx->backup.cam_has_backup = 1;
    jsonctx->backup.status = lyjson_ctx_status(jsonctx);
    jsonctx->backup.status_count = jsonctx->status.count;
    jsonctx->backup.value = jsonctx->value;
    jsonctx->backup.value_len = jsonctx->value_len;
    jsonctx->backup.input = jsonctx->in->current;
    jsonctx->backup.dynamic = jsonctx->dynamic;
    jsonctx->dynamic = 0;
}

void
lyjson_ctx_restore(struct lyjson_ctx *jsonctx)
{
    if (jsonctx->dynamic) {
        free((char *)jsonctx->value);
    }
    if (jsonctx->backup.cam_obj_ids && jsonctx->cam_obj_ids && jsonctx->backup.cam_obj_ids_count) {
        uint32_t n = (jsonctx->backup.cam_obj_ids_count < jsonctx->cam_obj_ids_cap) ?
                jsonctx->backup.cam_obj_ids_count : jsonctx->cam_obj_ids_cap;

        memcpy(jsonctx->cam_obj_ids, jsonctx->backup.cam_obj_ids, n * sizeof *jsonctx->cam_obj_ids);
    }
    while (jsonctx->cam_members_used > jsonctx->backup.cam_members_used) {
        free(jsonctx->cam_members[--jsonctx->cam_members_used].name);
    }
    jsonctx->backup.cam_has_backup = 0;
    jsonctx->status.count = jsonctx->backup.status_count;
    jsonctx->status.objs[jsonctx->backup.status_count - 1] = (void *)jsonctx->backup.status;
    jsonctx->value = jsonctx->backup.value;
    jsonctx->value_len = jsonctx->backup.value_len;
    jsonctx->in->current = jsonctx->backup.input;
    jsonctx->dynamic = jsonctx->backup.dynamic;
    jsonctx->backup.dynamic = 0;
}

void
lyjson_ctx_free(struct lyjson_ctx *jsonctx)
{
    uint32_t i;

    if (!jsonctx) {
        return;
    }

    ly_log_location_revert(0, 0, 1);

    if (jsonctx->dynamic) {
        free((char *)jsonctx->value);
    }
    if (jsonctx->backup.dynamic) {
        free((char *)jsonctx->backup.value);
    }
    for (i = 0; i < jsonctx->cam_members_used; ++i) {
        free(jsonctx->cam_members[i].name);
    }
    free(jsonctx->cam_members);
    free(jsonctx->cam_obj_ids);
    free(jsonctx->backup.cam_obj_ids);

    ly_set_erase(&jsonctx->status, NULL);

    free(jsonctx);
}
]=])
file(WRITE "${jsonlex}" "${source}")
