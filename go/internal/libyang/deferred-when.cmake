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
            if ((schema->module != lyd_node_module(node)) || strcmp(schema->name, LYD_NAME(node))) {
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
        if (top && (top != node) && !(top->flags & CAM_CASE_ENDED)) {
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

static void cam_remove_defaults(struct lyd_node *parent, ly_bool keep_state, struct lyd_node **diff);

/* Remove the hidden nodes, and what is below them from the queues before. If only defaults
 * are updated, given nodes and containers that have to stay do so, without their defaults. */
static LY_ERR
cam_remove_hidden(struct lyd_node **tree, const struct lys_module *mod, struct ly_set *node_when,
        struct ly_set *node_types, struct ly_set *meta_types, ly_bool only_defaults, ly_bool keep_state,
        struct lyd_node **diff)
{
    struct lyd_node *node, *top;
    uint32_t i, used, count = node_when->count;
    LY_ERR rc = LY_SUCCESS;

    for (i = 0; !rc && (i < count); ++i) {
        node = node_when->dnodes[i];
        top = (node && (node->flags & CAM_ENDS_CASE)) ? cam_ends_case(node, *tree) : NULL;
        if (top && (top != node) && !(top->flags & CAM_WHEN_FALSE)) {
            /* the container ends with the last given node in it, with a condition it is in the queue */
            top->flags |= CAM_WHEN_FALSE;
            rc = lysc_has_when(top->schema) ? LY_SUCCESS : ly_set_add(node_when, top, 1, NULL);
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
        if (only_defaults && cam_stays(node, keep_state)) {
            cam_remove_defaults(node, keep_state, diff);
            continue;
        }
        lyd_validate_autodel_node_del(tree, node, mod, 1, NULL, NULL, NULL, diff);
    }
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

    if (cases) {
        /* after an error they need not be in the queue */
        ly_set_clean(&cases->hidden, failed ? cam_show_hidden : NULL);
        cases->again = 0;
    }
    for (i = 0; i < node_when->count; ++i) {
        node = node_when->dnodes[i];
        node->flags |= (node->flags & LYD_WHEN_TRUE) ? CAM_PREVIOUS_WHEN : 0;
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
                        keep_state, diff), cleanup);
            }
            LY_CHECK_GOTO(rc = cam_keep_hidden(*tree, node_when, cases), cleanup);
            goto cleanup;
        }
        r = cam_remove_hidden(tree, mod, node_when, node_types, meta_types, hidden ? 1 : 0, keep_state, diff);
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

# A hidden node does not select its case.
replace_once([=[
        while ((match = lys_getnext_data(match, *first, &iter, scase, NULL))) {
            if (match->flags & LYD_NEW) {
]=] [=[
        while ((match = lys_getnext_data(match, *first, &iter, scase, NULL))) {
            if (cam_is_gone(match) || ((match->flags & LYD_DEFAULT) && !cam_stays(match, 0))) {
                continue;
            } else if (match->flags & LYD_NEW) {
]=])
# The creation of a node deletes those of other cases (RFC 7950 section 7.9), but an empty
# container is no such node (section 7.5.1). With metadata it is not removed silently either.
replace_once([=[
                /* a new case data found, nothing more to look for */
                found = 2;
                break;
]=] [=[
                found = 2;
                if (match->flags & LYD_DEFAULT) {
                    continue;
                }
                /* a new case data found, nothing more to look for */
                new_given = 1;
                break;
]=])
replace_once([=[
    struct lyd_node *match, *to_del;
    ly_bool found;
]=] [=[
    struct lyd_node *match, *to_del;
    ly_bool found, new_given = 0;
]=])
replace_once([=[
    if (old_case && new_case) {
        /* auto-delete old case */
]=] [=[
    if (old_case && new_case && !new_given) {
        LOG_LOCSET(&choic->node);
        LOGVAL(choic->module->ctx, NULL, LY_VCODE_DUPCASE, old_case->name, new_case->name);
        LOG_LOCBACK(1);
        return LY_EVALID;
    } else if (old_case && new_case) {
        /* auto-delete old case */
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
            cam_remove_defaults(*node, 0, diff);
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
    const struct lyd_node *node, *first = lyd_first_sibling(siblings);

    for (node = first ? first->prev : NULL; node && !node->schema; node = (node == first) ? NULL : node->prev) {
        LY_CHECK_RET((lyd_node_module(node) == schema->module) && !strcmp(LYD_NAME(node), schema->name), 1);
    }
    return 0;
}

ly_bool
cam_stays(const struct lyd_node *node, ly_bool keep_state)
{
    const struct lyd_node *child;

    LY_CHECK_RET(!(node->flags & LYD_DEFAULT) || (keep_state && (node->schema->flags & LYS_CONFIG_R)), 1);
    LY_CHECK_RET(node->schema->nodetype != LYS_CONTAINER, 0);
    LY_CHECK_RET(node->meta, 1);
    LY_LIST_FOR(lyd_child(node), child) {
        LY_CHECK_RET(cam_stays(child, keep_state), 1);
    }
    return 0;
}

void
cam_mark_new(struct lyd_node *node)
{
    if (cam_stays(node, 0)) {
        node->flags &= ~LYD_WHEN_TRUE;
        node->flags |= LYD_NEW;
    }
}

LY_ERR
cam_has_no_defaults(const struct lyd_node *node, ly_bool keep_state, ly_bool *none)
{
    *none = 0;
    LY_CHECK_RET(!(node->flags & LYD_DEFAULT) || !cam_stays(node, keep_state), LY_SUCCESS);
    return cam_default_ended(node, lyd_first_sibling(node), none);
}

uint16_t
cam_node_side(const struct lyd_node *node)
{
    const struct lysc_node *operation = lyd_parent(node)->schema, *input, *output;
    const char *name = LYD_NAME(node);

    LY_CHECK_RET(node->schema, node->schema->flags & (LYS_IS_INPUT | LYS_IS_OUTPUT));
    LY_CHECK_RET(!lyd_node_module(node), 0);
    input = cam_find_schema(operation, lyd_node_module(node), name, strlen(name), 0);
    output = cam_find_schema(operation, lyd_node_module(node), name, strlen(name), LYS_GETNEXT_OUTPUT);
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
cam_remove_defaults(struct lyd_node *parent, ly_bool keep_state, struct lyd_node **diff)
{
    struct lyd_node *node, *next;

    LY_CHECK_RET(!parent->schema || !(parent->schema->nodetype & LYD_NODE_INNER), );
    LY_LIST_FOR_SAFE(lyd_child(parent), next, node) {
        if (cam_stays(node, keep_state)) {
            cam_remove_defaults(node, keep_state, diff);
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
            cam_remove_defaults(node, keep_state, diff);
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

struct ly_ht;
struct ly_path;
struct ly_path_predicate;
struct lyd_dup_inst;
struct lyd_value;
struct lyd_value_union;
struct lysc_type_leafref;
struct lysc_type_union;
LY_ERR cam_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg, const struct lyxp_set *caller,
        uint32_t options, ly_bool adopt);
LY_ERR cam_add_readings(const struct ly_ctx *ctx, const struct lyd_value *value, const struct lyd_node *tree,
        struct ly_set *texts);
LY_ERR cam_settle_at(const struct lyd_value *value, const struct lyd_node *target, const struct lyd_node *tree,
        struct lyd_value *settled, ly_bool *valid);
LY_ERR cam_read_at(const struct lyd_value *value, const struct lyd_node *target, const struct lyd_node *tree,
        struct lyd_value *read, ly_bool *same);
LY_ERR cam_find_sibling(const struct lyd_node *siblings, const struct lyd_node *wanted, struct lyd_node **match);
LY_ERR cam_find_entry(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options,
        struct lyd_node **match);
LY_ERR cam_find_pair(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options,
        struct ly_ht **pairs, struct lyd_node **match);
LY_ERR cam_diff_merge(const struct lyd_node *target, const struct lyd_node *source, struct lyd_node **diff);
struct lyd_dup_inst *cam_get_item(struct ly_ht **items, const struct lyd_node *node);
LY_ERR cam_same_readings(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2,
        ly_bool *same);
LY_ERR cam_same_value(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2,
        ly_bool settled, ly_bool *same);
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

/* Whether the node or an ancestor is hidden. */
ly_bool cam_is_hidden(const struct lyd_node *node);
ly_bool cam_is_gone(const struct lyd_node *node);

/* Private options to compare data of which only one side may be validated. An implicit node
 * can be missing on the other side. A value of a union can have another text if validation
 * gives both the same type, such as 1.50 and the number 1.5. */
#define CAM_COMPARE_GIVEN 0x100u
#define CAM_COMPARE_UNSETTLED 0x200u

/* Option of lyd_new_implicit() for data that can have defaults and have changed since. */
#define CAM_IMPLICIT_RENEW 0x80000000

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

/* Whether there is an opaque node for the schema node. They are behind all others. */
ly_bool cam_has_opaque(const struct lyd_node *siblings, const struct lysc_node *schema);

/* Whether a node is not removed together with the defaults around it: a given node, a default of
 * state data if they are kept, or a container with such a node or with metadata. The metadata of an
 * empty container is data of the caller, but it selects no case. */
ly_bool cam_stays(const struct lyd_node *node, ly_bool keep_state);

/* Whether a container that stays has no defaults, because its case has ended. */
LY_ERR cam_has_no_defaults(const struct lyd_node *node, ly_bool keep_state, ly_bool *none);

/* Mark a node as new in its tree, if it is no default. Validation has not accepted it there yet,
 * so it reports a false condition of the node. */
void cam_mark_new(struct lyd_node *node);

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

/* Whether the keys of two entries can be the same values. */
static LY_ERR
cam_same_keys(const struct lyd_node *entry1, const struct lyd_node *entry2, uint32_t options, ly_bool *same)
{
    const struct lyd_node *key1, *key2;

    *same = 1;
    for (key1 = cam_first_key(entry1), key2 = cam_first_key(entry2); *same && key1 && key2;
            key1 = cam_next_key(key1), key2 = cam_next_key(key2)) {
        *same = (options & CAM_COMPARE_UNSETTLED) || !strcmp(lyd_get_value(key1), lyd_get_value(key2));
        if (*same) {
            LY_CHECK_RET(cam_same_value(LYD_CTX(entry1), &((const struct lyd_node_term *)key1)->value,
                    &((const struct lyd_node_term *)key2)->value, 1, same));
        }
    }
    return LY_SUCCESS;
}

/* Add the entries whose keys can be the same values as the wanted ones. */
static LY_ERR
cam_find_unsettled(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options, struct ly_set *matches)
{
    struct cam_search search = {0};
    struct lyxp_set format = {.format = LY_VALUE_JSON};
    struct ly_set entries = {0};
    const struct lyd_node *key;
    ly_bool same;
    uint32_t i;
    LY_ERR rc = LY_SUCCESS;

    for (key = cam_first_key(wanted); key; key = cam_next_key(key)) {
        LY_CHECK_GOTO(rc = cam_add_wanted(&search, key, NULL), cleanup);
    }
    rc = cam_start_search(&search, wanted->schema, &format);
    if (!rc) {
        rc = cam_find_entries(&search, wanted->schema, siblings, &entries);
    } else if (rc == CAM_NO_ENTRY) {
        rc = LY_SUCCESS;
    }
    for (i = 0; !rc && (i < entries.count); ++i) {
        rc = cam_same_keys(wanted, entries.dnodes[i], options, &same);
        if (!rc && same) {
            rc = ly_set_add(matches, entries.dnodes[i], 1, NULL);
        }
    }

cleanup:
    cam_free_search(&search);
    ly_set_erase(&entries, NULL);
    return rc;
}

/* Find the entry of a list or leaf-list with the same keys in other data. The type of a key in
 * a union can depend on the nodes around it, and only validation settles that. If there is no
 * entry with the types that the keys have, take one whose keys can still get the same types.
 * It must be the only one, also in the other direction. */
LY_ERR
cam_find_entry(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options, struct lyd_node **match)
{
    const struct lyd_node *key;
    struct ly_set matches = {0}, back = {0};
    LY_ERR rc;

    rc = lyd_find_sibling_first(siblings, wanted, match);
    if ((rc != LY_ENOTFOUND) || !siblings || !wanted->schema || !(wanted->schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) ||
            lysc_is_dup_inst_list(wanted->schema)) {
        return rc;
    }
    for (key = cam_first_key(wanted); key; key = cam_next_key(key)) {
        if (cam_can_change(((const struct lysc_node_leaf *)key->schema)->type)) {
            break;
        }
    }
    LY_CHECK_RET(!key, rc);

    LY_CHECK_GOTO(rc = cam_find_unsettled(siblings, wanted, options, &matches), cleanup);
    if (matches.count == 1) {
        LY_CHECK_GOTO(rc = cam_find_unsettled(wanted, matches.dnodes[0], options, &back), cleanup);
    }
    if (back.count == 1) {
        *match = matches.dnodes[0];
    } else {
        rc = LY_ENOTFOUND;
    }

cleanup:
    ly_set_erase(&matches, NULL);
    ly_set_erase(&back, NULL);
    return rc;
}

/* Whether validation can change the entries of state data: it settles a type or adds implicit nodes. */
static ly_bool
cam_is_unsettled(const struct lysc_node *schema)
{
    return (schema->nodetype == LYS_LIST) || cam_can_change(((const struct lysc_node_leaflist *)schema)->type);
}

/* Whether only one of two entries is implicit, and this matters. */
static ly_bool
cam_is_apart(const struct lyd_node *node1, const struct lyd_node *node2, ly_bool apart)
{
    return apart && ((node1->flags ^ node2->flags) & LYD_DEFAULT);
}

/* Get the next entry without a pair that can be the same as the wanted one. */
static LY_ERR
cam_next_unsettled(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options, ly_bool apart,
        struct ly_ht **pairs, struct ly_ht **searches, struct lyd_node **match)
{
    struct lyd_dup_inst *search, *pair;
    struct ly_set found = {0};
    struct lyd_node *iter;
    LY_ERR rc = LY_SUCCESS;

    /* equal entries share a search, and its set starts with the first of them */
    *match = NULL;
    LY_CHECK_RET(lyd_find_sibling_first(wanted, wanted, &iter));
    search = cam_get_item(searches, iter);
    LY_CHECK_RET(!search, LY_EMEM);
    if (!search->used) {
        search->used = 1;
        if (wanted->schema->nodetype == LYS_LEAFLIST) {
            LY_CHECK_GOTO(rc = cam_find_unsettled(siblings, wanted, options, &found), cleanup);
        }
        LYD_LIST_FOR_INST(siblings, wanted->schema, iter) {
            if ((wanted->schema->nodetype == LYS_LEAFLIST) ? ly_set_contains(&found, iter, NULL) :
                    !lyd_compare_single(wanted, iter, options | LYD_COMPARE_FULL_RECURSION)) {
                LY_CHECK_GOTO(rc = ly_set_add(search->set, iter, 1, NULL), cleanup);
            }
        }
    }
    while (!*match && (search->used < search->set->count)) {
        iter = search->set->dnodes[search->used++];
        pair = cam_get_item(pairs, iter);
        LY_CHECK_ERR_GOTO(!pair, rc = LY_EMEM, cleanup);
        *match = ((pair->set->count == 1) && !cam_is_apart(wanted, iter, apart)) ? iter : NULL;
    }

cleanup:
    ly_set_erase(&found, NULL);
    return rc;
}

/* Get the entry itself or the next one that is given, or NULL if there is none. */
static struct lyd_node *
cam_next_given(struct lyd_node *entry, const struct lysc_node *schema, ly_bool apart)
{
    for ( ; entry && (entry->schema == schema); entry = entry->next) {
        if (!apart || !(entry->flags & LYD_DEFAULT)) {
            return entry;
        }
    }
    return NULL;
}

/* Pair all entries with the ones in the same places if all of these can be the same. A diff of
 * such data is empty, for example after the diff between them was applied. */
static LY_ERR
cam_pair_places(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options, ly_bool apart,
        struct ly_ht **pairs)
{
    const struct lysc_node *schema = wanted->schema;
    struct lyd_node *node, *other, *first, *second;
    struct lyd_dup_inst *item1, *item2;
    ly_bool same = 1;

    LY_CHECK_RET(lyd_find_sibling_val(wanted, schema, NULL, 0, &node));
    first = cam_next_given(node, schema, apart);
    lyd_find_sibling_val(siblings, schema, NULL, 0, &node);
    second = cam_next_given(node, schema, apart);
    for (node = first, other = second; node && other; node = cam_next_given(node->next, schema, apart),
            other = cam_next_given(other->next, schema, apart)) {
        if (schema->nodetype == LYS_LEAFLIST) {
            LY_CHECK_RET(cam_same_keys(node, other, options, &same));
        } else {
            same = !lyd_compare_single(node, other, options | LYD_COMPARE_FULL_RECURSION);
        }
        LY_CHECK_RET(!same, LY_SUCCESS);
    }
    LY_CHECK_RET(node || other, LY_SUCCESS);

    for (node = first, other = second; node; node = cam_next_given(node->next, schema, apart),
            other = cam_next_given(other->next, schema, apart)) {
        item1 = cam_get_item(pairs, node);
        item2 = cam_get_item(pairs, other);
        LY_CHECK_RET(!item1 || !item2, LY_EMEM);
        LY_CHECK_RET(ly_set_add(item1->set, other, 1, NULL));
        LY_CHECK_RET(ly_set_add(item2->set, node, 1, NULL));
    }
    return LY_SUCCESS;
}

/* Pair all entries of a list or leaf-list with the ones of other data. The ones that are equal
 * now come first. If one tree can lack implicit entries, a given entry does not belong to one of
 * these. The set of an entry starts with it and ends with its partner. */
static LY_ERR
cam_pair_entries(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options, struct ly_ht **pairs)
{
    struct lyd_dup_inst *item, *other;
    struct lyd_node *node, *first, *match;
    struct ly_ht *used = NULL, *searches = NULL;
    uint32_t flags = 0;
    ly_bool apart, settled;
    LY_ERR rc = LY_SUCCESS;

    LYD_LIST_FOR_INST(wanted, wanted->schema, node) {
        flags |= node->flags;
    }
    LYD_LIST_FOR_INST(siblings, wanted->schema, node) {
        flags |= node->flags;
    }
    apart = (options & CAM_COMPARE_GIVEN) && (flags & LYD_DEFAULT);
    LY_CHECK_GOTO(rc = cam_pair_places(siblings, wanted, options, apart, pairs), cleanup);
    for (settled = 1; siblings; settled = 0) {
        LYD_LIST_FOR_INST(wanted, wanted->schema, node) {
            item = cam_get_item(pairs, node);
            LY_CHECK_ERR_GOTO(!item, rc = LY_EMEM, cleanup);
            if (item->set->count > 1) {
                continue;
            } else if (settled) {
                rc = lyd_find_sibling_first(siblings, node, &first);
                LY_CHECK_GOTO(rc && (rc != LY_ENOTFOUND), cleanup);
                do {
                    match = first;
                    rc = lyd_dup_inst_next(&match, &used);
                } while (!rc && match && cam_is_apart(node, match, apart));
            } else {
                rc = cam_next_unsettled(siblings, node, options, apart, pairs, &searches, &match);
            }
            LY_CHECK_GOTO(rc, cleanup);
            if (match) {
                other = cam_get_item(pairs, match);
                LY_CHECK_ERR_GOTO(!other, rc = LY_EMEM, cleanup);
                if (other->set->count == 1) {
                    LY_CHECK_GOTO(rc = ly_set_add(item->set, match, 1, NULL), cleanup);
                    LY_CHECK_GOTO(rc = ly_set_add(other->set, node, 1, NULL), cleanup);
                }
            }
        }
        if (!settled || !cam_is_unsettled(wanted->schema)) {
            break;
        }
    }

    /* the ones without a pair are known now, too */
    LYD_LIST_FOR_INST(wanted, wanted->schema, node) {
        item = cam_get_item(pairs, node);
        LY_CHECK_ERR_GOTO(!item, rc = LY_EMEM, cleanup);
        item->used = 1;
    }
    LYD_LIST_FOR_INST(siblings, wanted->schema, node) {
        item = cam_get_item(pairs, node);
        LY_CHECK_ERR_GOTO(!item, rc = LY_EMEM, cleanup);
        item->used = 1;
    }

cleanup:
    lyd_dup_inst_free(used);
    lyd_dup_inst_free(searches);
    return rc;
}

/* Find the entry of other data that belongs to one of state data. These can be equal, so the
 * content is not enough, and both directions must find the same pairs. The table also has the
 * entries of the other data. */
LY_ERR
cam_find_pair(const struct lyd_node *siblings, const struct lyd_node *wanted, uint32_t options, struct ly_ht **pairs,
        struct lyd_node **match)
{
    struct lyd_dup_inst *item;

    *match = NULL;
    item = cam_get_item(pairs, wanted);
    LY_CHECK_RET(!item, LY_EMEM);
    if (!item->used) {
        LY_CHECK_RET(cam_pair_entries(siblings, wanted, options, pairs));
    }
    if (item->set->count > 1) {
        *match = item->set->dnodes[1];
    }
    return LY_SUCCESS;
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
                !lyd_find_sibling_opaq_next(siblings, scnode->name, &sub)) {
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
        if (!lysc_is_dup_inst_list(node->schema)) {
            /* if it exists, there is nothing to update */
]=] [=[
        if (!lysc_is_dup_inst_list(node->schema) && (node->flags & LYD_DEFAULT)) {
            node->flags &= ~(LYD_DEFAULT | LYD_WHEN_TRUE);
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
            if (!(options & LYD_NEW_PATH_UPDATE) && cam_has_opaque(cur_parent ? lyd_child(cur_parent) : parent, schema)) {
                LOGVAL(ctx, NULL, LYVE_REFERENCE, "Path \"%s\" already exists.", path);
                ret = LY_EEXIST;
                goto cleanup;
            }

            if (options & LYD_NEW_PATH_OPAQ) {
]=])
replace_once([=[
    /* create all the non-existing nodes in a loop */
    for ( ; path_idx < LY_ARRAY_COUNT(p); ++path_idx) {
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
# An empty anyxml node can have the JSON value null, which only the hints tell.
replace_once("        /* only free value in this case */
        return LY_SUCCESS;"
             "        /* only free value in this case */
        t->hints = hints;
        return LY_SUCCESS;")
# The text of an empty object gives no nodes. It was then kept as the value and freed
# although it belongs to the caller.
foreach(indent IN ITEMS "" "    ")
    replace_once("
            ${indent}if (use_value) {
                ${indent}free((void *)value);
                ${indent}value = NULL;
            ${indent}}"
                 "
            ${indent}if (use_value) {
                ${indent}free((void *)value);
            ${indent}}
            ${indent}value = NULL;")
endforeach()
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
        term->flags &= ~(LYD_DEFAULT | LYD_WHEN_TRUE);
        term->flags |= LYD_NEW;
]=])
# So is a node with another value.
replace_once([=[
    if (val_change) {
        term->flags |= LYD_NEW;
    }
]=] [=[
    if (val_change) {
        term->flags |= LYD_NEW;
        term->flags &= is_dflt ? ~0u : ~(uint32_t)LYD_WHEN_TRUE;
    }
]=])
replace_once([=[
            lyd_anydata_switch_value(new_any, node);
]=] [=[
            lyd_anydata_switch_value(new_any, node);
            cam_mark_new(node);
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

/* Whether two values of the same node are the same one. The number 1 and the string "1" in a
 * union are not. If the type depends on other nodes, it is only known after validation, and
 * other data can give another one: the value can then have any type that accepts it, up to the
 * first one that always does. If @p settled is set, the types before the one that it has now
 * are out, as validation has rejected them. Otherwise that must hold for one value at most.
 * A type can also change the text, such as 1.50 to 1.5. */
LY_ERR
cam_same_value(const struct ly_ctx *ctx, const struct lyd_value *value1, const struct lyd_value *value2,
        ly_bool settled, ly_bool *same)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)value1->realtype;
    const struct lyd_value_union *subvalues[2];
    struct lyd_value member[2];
    enum {REJECTS, BEFORE, ACCEPTS} *types;
    LY_ARRAY_COUNT_TYPE count, u;
    uint32_t index, now, round, i;
    ly_bool reached;
    LY_ERR rc = LY_SUCCESS;

    *same = !strcmp(lyd_value_get_canonical(ctx, value1), lyd_value_get_canonical(ctx, value2));
    if ((type_u->basetype != LY_TYPE_UNION) || (value1->realtype != value2->realtype)) {
        return LY_SUCCESS;
    }
    if (!*same && cam_needs_instance(value1->realtype)) {
        LY_CHECK_RET(cam_same_readings(ctx, value1, value2, same));
    }
    LY_CHECK_RET(!*same, LY_SUCCESS);
    subvalues[0] = value1->subvalue;
    subvalues[1] = value2->subvalue;
    now = cam_union_index(type_u, subvalues[0]);
    if (now == cam_union_index(type_u, subvalues[1])) {
        LY_CHECK_RET(cam_same_value(ctx, &subvalues[0]->value, &subvalues[1]->value, settled, same));
    } else {
        *same = 0;
    }
    LY_CHECK_RET(*same || !cam_needs_instance(value1->realtype), LY_SUCCESS);

    count = LY_ARRAY_COUNT(type_u->types);
    types = calloc(2 * count, sizeof *types);
    LY_CHECK_RET(!types, LY_EMEM);
    for (i = 0; i < 2; ++i) {
        now = cam_union_index(type_u, subvalues[i]);
        reached = 0;
        for (round = 0; round <= count; ++round) {
            if (!cam_union_try(type_u, subvalues[i], round, &index)) {
                continue;
            }
            reached |= (index == now);
            rc = cam_union_member(ctx, type_u, index, subvalues[i], &member[0]);
            LY_CHECK_GOTO(rc == LY_EMEM, cleanup);
            if (rc) {
                continue;
            }
            LYSC_GET_TYPE_PLG(member[0].realtype->plugin_ref)->free(ctx, &member[0]);
            types[2 * index + i] = reached ? ACCEPTS : BEFORE;
            if (!cam_needs_instance(type_u->types[index])) {
                break;
            }
        }
    }

    rc = LY_SUCCESS;
    for (u = 0; !rc && !*same && (u < count); ++u) {
        if (!types[2 * u] || !types[2 * u + 1] || (types[2 * u] + types[2 * u + 1] < (settled ? 2 * ACCEPTS : BEFORE + ACCEPTS))) {
            continue;
        }
        LY_CHECK_GOTO(rc = cam_union_member(ctx, type_u, u, subvalues[0], &member[0]), cleanup);
        rc = cam_union_member(ctx, type_u, u, subvalues[1], &member[1]);
        if (!rc) {
            rc = cam_same_value(ctx, &member[0], &member[1], settled, same);
            LYSC_GET_TYPE_PLG(member[1].realtype->plugin_ref)->free(ctx, &member[1]);
        }
        LYSC_GET_TYPE_PLG(member[0].realtype->plugin_ref)->free(ctx, &member[0]);
    }

cleanup:
    free(types);
    return rc;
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
# What validation has accepted in the source is new in the target.
replace_once([=[
                elem->flags |= LYD_NEW;
]=] [=[
                elem->flags |= LYD_NEW;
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
# A default is no data, so the metadata of the source does not give way to it.
replace_once([=[
    if (match_trg) {
        /* call callback */
]=] [=[
    if (match_trg && match_trg->schema && (match_trg->flags & LYD_DEFAULT) && !match_trg->meta) {
        LY_LIST_FOR(sibling_src->meta, meta) {
            LY_CHECK_RET(lyd_dup_meta_single(meta, match_trg, NULL));
        }
    }
    if (match_trg) {
        /* call callback */
]=])
replace_once([=[
    struct lyd_node_opaq *opaq_trg, *opaq_src;
    const struct lyd_node_any *any;
]=] [=[
    struct lyd_node_opaq *opaq_trg, *opaq_src;
    const struct lyd_meta *meta;
    const struct lyd_node_any *any;
]=])
# Validation passes the first node of a module, not that of the whole data, to search only
# there. A default without a node to insert before was put after the module before this one.
replace_once([=[
    struct lyd_node *anchor;

    assert(first_sibling && node);

    if (*first_sibling) {
        /* keep some order: data nodes, ext nodes, opaque nodes */
        anchor = (*first_sibling)->prev;
]=] [=[
    struct lyd_node *anchor, *first;

    assert(first_sibling && node);

    if (*first_sibling) {
        /* keep some order: data nodes, ext nodes, opaque nodes */
        first = lyd_first_sibling(*first_sibling);
        anchor = first->prev;
]=])
replace_once("            lyd_insert_after_node(first_sibling, anchor, node);"
             "            lyd_insert_after_node(&first, anchor, node);")
replace_once([=[
            assert(!(*first_sibling_p)->prev->next);
            (*first_sibling_p)->prev = node;
]=] [=[
            lyd_first_sibling(*first_sibling_p)->prev = node;
]=])
replace_once([=[
#include "plugins_types.h"
#include "set.h"
]=] [=[
#include "plugins_types.h"
#include "printer_data.h"
#include "set.h"
]=])

# Diff and merge compare values. The text of a union value does not tell its type. A colon
# in an unknown node does not always follow a prefix.
replace_range([=[
/**
 * @brief Compare 2 nodes values including opaque node values.
]=] [=[
/**
 * @brief Compare 2 data nodes if they are equivalent regarding the schema tree.
]=] [=[
/* Get the value of a node, with the name of a module in place of an XML prefix. Without such
 * a module, there is no prefix but a text with a colon, such as a time or a URI. */
static LY_ERR
cam_plain_value(const struct lyd_node *node, const char **value, char **dynamic)
{
    const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)node;
    const struct lys_module *mod;
    const char *col;

    *dynamic = NULL;
    *value = lyd_get_value(node);
    if (node->schema || ((opaq->format != LY_VALUE_XML) && (opaq->format != LY_VALUE_STR_NS)) ||
            !(col = strchr(*value, ':'))) {
        return LY_SUCCESS;
    }
    mod = ly_resolve_prefix(LYD_CTX(node), *value, col - *value, opaq->format, opaq->val_prefix_data);
    if (mod) {
        if (asprintf(dynamic, "%s%s", mod->name, col) == -1) {
            *dynamic = NULL;
            LOGMEM_RET(LYD_CTX(node));
        }
        *value = *dynamic;
    }
    return LY_SUCCESS;
}

/**
 * @brief Compare 2 nodes values including opaque node values.
 *
 * @param[in] node1 First node to compare.
 * @param[in] node2 Second node to compare.
 * @param[in] options Various @ref datacompareoptions.
 * @return LY_SUCCESS if equal.
 * @return LY_ENOT if not equal.
 * @return LY_ERR on error.
 */
static LY_ERR
lyd_compare_single_value(const struct lyd_node *node1, const struct lyd_node *node2, uint32_t options)
{
    const struct lyd_node_opaq *opaq1 = (const struct lyd_node_opaq *)node1, *opaq2 = (const struct lyd_node_opaq *)node2;
    const char *val1, *val2;
    char *dyn1 = NULL, *dyn2 = NULL;
    ly_bool same;
    LY_ERR rc;

    if (node1->schema && node2->schema && (LYD_CTX(node1) == LYD_CTX(node2))) {
        LY_CHECK_RET(!(options & CAM_COMPARE_UNSETTLED) && strcmp(lyd_get_value(node1), lyd_get_value(node2)), LY_ENOT);
        LY_CHECK_RET(cam_same_value(LYD_CTX(node1), &((const struct lyd_node_term *)node1)->value,
                &((const struct lyd_node_term *)node2)->value, 0, &same));
        return same ? LY_SUCCESS : LY_ENOT;
    }
    if (!node1->schema && !node2->schema && (opaq1->format == LY_VALUE_XML) && (opaq2->format == LY_VALUE_XML) &&
            !lyxml_value_compare(LYD_CTX(node1), opaq1->value, opaq1->val_prefix_data, LYD_CTX(node2), opaq2->value,
            opaq2->val_prefix_data)) {
        return LY_SUCCESS;
    }

    LY_CHECK_GOTO(rc = cam_plain_value(node1, &val1, &dyn1), cleanup);
    LY_CHECK_GOTO(rc = cam_plain_value(node2, &val2, &dyn2), cleanup);
    rc = strcmp(val1, val2) ? LY_ENOT : LY_SUCCESS;

cleanup:
    free(dyn1);
    free(dyn2);
    return rc;
}

/* Whether two unknown nodes have the same name. That of the module is not always known. */
static ly_bool
cam_same_name(const struct lyd_node *node1, const struct lyd_node *node2)
{
    const struct lyd_node_opaq *opaq1 = (const struct lyd_node_opaq *)node1, *opaq2 = (const struct lyd_node_opaq *)node2;
    const struct lys_module *mod1, *mod2;

    if (strcmp(opaq1->name.name, opaq2->name.name)) {
        return 0;
    } else if (opaq1->format == opaq2->format) {
        return !opaq1->name.module_ns || !opaq2->name.module_ns || !strcmp(opaq1->name.module_ns, opaq2->name.module_ns);
    }
    mod1 = lyd_node_module(node1);
    mod2 = lyd_node_module(node2);
    return !mod1 || !mod2 || !strcmp(mod1->name, mod2->name);
}

/* Whether JSON values have different types, such as 1 and "1". XML and LYB data have none. */
static ly_bool
cam_other_type(const struct lyd_node_opaq *opaq1, const struct lyd_node_opaq *opaq2)
{
    return (opaq1->format == LY_VALUE_JSON) && (opaq2->format == LY_VALUE_JSON) && (opaq1->hints != LYD_HINT_DATA) &&
           (opaq2->hints != LYD_HINT_DATA) && (opaq1->hints != opaq2->hints);
}

static LY_ERR lyd_compare_single_data(const struct lyd_node *node1, const struct lyd_node *node2, uint32_t options);

struct cam_unknown {
    const struct lyd_node *node;
    uint32_t pos;
};

static int
cam_compare_names(const void *ptr1, const void *ptr2)
{
    const struct cam_unknown *item1 = ptr1, *item2 = ptr2;
    int order;

    order = strcmp(LYD_NAME(item1->node), LYD_NAME(item2->node));
    return order ? order : (item1->pos > item2->pos) - (item1->pos < item2->pos);
}

/* Compare the remaining siblings, which are all unknown. Only the order of the ones with the
 * same name matters, as they can be the entries of a list. */
static LY_ERR
cam_compare_unknown(const struct lyd_node *node1, const struct lyd_node *node2, uint32_t options)
{
    const struct lyd_node *siblings[2] = {node1, node2}, *iter;
    struct cam_unknown *items[2] = {0}, match;
    uint32_t count[2] = {0}, i, k;
    LY_ERR rc = LY_ENOT;

    for (i = 0; i < 2; ++i) {
        LY_LIST_FOR(siblings[i], iter) {
            LY_CHECK_GOTO(iter->schema, cleanup);
            ++count[i];
        }
        items[i] = malloc(count[i] * sizeof *items[i]);
        LY_CHECK_ERR_GOTO(!items[i], rc = LY_EMEM, cleanup);
        k = 0;
        LY_LIST_FOR(siblings[i], iter) {
            items[i][k].node = iter;
            items[i][k].pos = k;
            ++k;
        }
        qsort(items[i], count[i], sizeof *items[i], cam_compare_names);
    }
    LY_CHECK_GOTO(count[0] != count[1], cleanup);

    for (i = 0; i < count[0]; ++i) {
        node1 = items[0][i].node;
        for (k = i; (k < count[1]) && !cam_same_name(node1, items[1][k].node); ++k) {
            /* the same name in another module */
            LY_CHECK_GOTO(strcmp(LYD_NAME(node1), LYD_NAME(items[1][k].node)), cleanup);
        }
        LY_CHECK_GOTO(k == count[1], cleanup);
        match = items[1][k];
        memmove(&items[1][i + 1], &items[1][i], (k - i) * sizeof match);
        LY_CHECK_ERR_GOTO(k = lyd_compare_single_data(node1, match.node, options), rc = k, cleanup);
    }
    rc = LY_SUCCESS;

cleanup:
    free(items[0]);
    free(items[1]);
    return rc;
}

/* Go to the next nodes that can be a pair. An implicit node can be missing on the other side,
 * but not if only some of the default entries of a leaf-list are missing. */
static ly_bool
cam_next_pair(const struct lyd_node **node1, const struct lyd_node **node2, const struct lysc_node *last, uint32_t options)
{
    const struct lyd_node **nodes[] = {node1, node2}, *other;
    uint32_t i;

    for (i = 0; (options & CAM_COMPARE_GIVEN) && (i < 2); ++i) {
        other = *nodes[1 - i];
        while (*nodes[i] && ((*nodes[i])->flags & LYD_DEFAULT) && ((*nodes[i])->schema != last) &&
                (!other || (other->schema != (*nodes[i])->schema))) {
            *nodes[i] = (*nodes[i])->next;
        }
    }
    return *node1 && *node2;
}

/* Whether an unknown node directly in anydata is known by its name and the module of anydata.
 * JSON data leaves out the name of that module, and it is not looked up when it is read. */
static ly_bool
cam_has_schema(const struct lyd_node *node)
{
    const struct lyd_node_opaq *opaq = (const struct lyd_node_opaq *)node;
    const struct lys_module *mod;

    if (node->schema || (opaq->format != LY_VALUE_JSON) || !opaq->name.module_name) {
        return 0;
    }
    mod = ly_ctx_get_module_implemented(LYD_CTX(node), opaq->name.module_name);
    return mod && lys_find_child(NULL, NULL, mod, NULL, 0, opaq->name.name, 0, 0);
}

/* Get a copy of the nodes in anydata in which these are not unknown, or NULL without any. */
static LY_ERR
cam_name_modules(const struct lyd_node *content, struct lyd_node **copy)
{
    const struct ly_ctx *ctx = LYD_CTX(content);
    const struct lyd_node *iter;
    struct lyd_node *node, *next, *unknown = NULL, *known = NULL;
    uint32_t *prev_lo, temp_lo = 0;
    char *text = NULL;
    LY_ERR rc = LY_SUCCESS;

    *copy = NULL;
    for (iter = content; iter && !cam_has_schema(iter); iter = iter->next) {}
    LY_CHECK_RET(!iter, LY_SUCCESS);

    LY_CHECK_RET(lyd_dup_siblings(content, NULL, LYD_DUP_RECURSIVE | LYD_DUP_WITH_FLAGS, copy));
    LY_LIST_FOR_SAFE(*copy, next, node) {
        if (cam_has_schema(node)) {
            *copy = (node == *copy) ? next : *copy;
            lyd_unlink_tree(node);
            LY_CHECK_GOTO(rc = lyd_insert_sibling(unknown, node, &unknown), cleanup);
        }
    }

    /* names at the top of a document have their module */
    prev_lo = ly_temp_log_options(&temp_lo);
    rc = lyd_print_mem(&text, unknown, LYD_JSON, LYD_PRINT_SIBLINGS | LYD_PRINT_SHRINK);
    rc = rc ? rc : lyd_parse_data_mem(ctx, text, LYD_JSON, LYD_PARSE_ONLY | LYD_PARSE_OPAQ, 0, &known);
    ly_temp_log_options(prev_lo);
    LY_LIST_FOR_SAFE(rc ? NULL : known, next, node) {
        known = next;
        lyd_unlink_tree(node);
        LY_CHECK_GOTO(rc = lyd_insert_sibling(*copy, node, copy), cleanup);
    }

cleanup:
    free(text);
    lyd_free_siblings(unknown);
    lyd_free_siblings(known);
    if (rc) {
        lyd_free_siblings(*copy);
        *copy = NULL;
    }
    return rc;
}

/* Compare the nodes in anydata or anyxml. */
static LY_ERR
cam_compare_content(const struct lyd_node *content1, const struct lyd_node *content2, uint32_t options)
{
    struct lyd_node *copy1 = NULL, *copy2 = NULL;
    LY_ERR rc;

    rc = lyd_compare_siblings_(content1, content2, options, 1);
    LY_CHECK_RET(rc != LY_ENOT, rc);

    LY_CHECK_GOTO(rc = cam_name_modules(content1, &copy1), cleanup);
    LY_CHECK_GOTO(rc = cam_name_modules(content2, &copy2), cleanup);
    rc = LY_ENOT;
    if (copy1 || copy2) {
        rc = lyd_compare_siblings_(copy1 ? copy1 : content1, copy2 ? copy2 : content2, options, 1);
    }

cleanup:
    lyd_free_siblings(copy1);
    lyd_free_siblings(copy2);
    return (rc == LY_EMEM) ? rc : (rc ? LY_ENOT : LY_SUCCESS);
}

]=])
replace_once([=[
        if ((!node1->schema && !node2->schema) || (node1->schema && (node1->schema->nodetype & LYD_NODE_TERM)) ||
]=] [=[
        if (!node1->schema && !node2->schema && (!cam_same_name(node1, node2) ||
                cam_other_type((const struct lyd_node_opaq *)node1, (const struct lyd_node_opaq *)node2))) {
            return LY_ENOT;
        }
        if ((!node1->schema && !node2->schema) || (node1->schema && (node1->schema->nodetype & LYD_NODE_TERM)) ||
]=])
# A node can be empty on either side. The hints are not set in XML.
replace_once([=[
            if ((any1->child && !any2->child) || (any1->value && !any2->value)) {
                /* different value type */
]=] [=[
            if ((!any1->child != !any2->child) || (!any1->value != !any2->value) ||
                    (any1->value && any1->hints && any2->hints && (any1->hints != any2->hints))) {
                /* different value type */
]=])
replace_once("return lyd_compare_siblings_(any1->child, any2->child, options, 1);"
             "return cam_compare_content(any1->child, any2->child, options);")
# The hash of a union value depends on its type, which may not be settled.
replace_once("    if (!(options & LYD_COMPARE_OPAQ) && (node1->hash != node2->hash)) {"
             "    if (!(options & (LYD_COMPARE_OPAQ | CAM_COMPARE_GIVEN | CAM_COMPARE_UNSETTLED)) && (node1->hash != node2->hash)) {")
replace_once([=[
            if ((r = lyd_compare_single_value(node1, node2))) {
                return r;
            }
        }
]=] [=[
            if ((r = lyd_compare_single_value(node1, node2, options))) {
                return r;
            }
        }
]=])
replace_once([=[
            if ((r = lyd_compare_single_value(node1, node2))) {
                return r;
            }

            return LY_SUCCESS;
]=] [=[
            if ((r = lyd_compare_single_value(node1, node2, options))) {
                return r;
            }

            return LY_SUCCESS;
]=])
replace_once([=[
    const struct lyd_node *iter2;

    while (node1 && node2) {
]=] [=[
    const struct lyd_node *iter2;
    const struct lysc_node *last = NULL;

    while (cam_next_pair(&node1, &node2, last, options)) {
        if (!node1->schema && !node2->schema && !cam_same_name(node1, node2)) {
            return cam_compare_unknown(node1, node2, options | LYD_COMPARE_FULL_RECURSION);
        }
        last = node1->schema;

]=])
replace_once("            r = lyd_find_sibling_first(node2, node1, (struct lyd_node **)&iter2);"
             "            r = cam_find_entry(node2, node1, options, (struct lyd_node **)&iter2);")

# The defaults of a leaf-list are in use only without given entries (RFC 7950, 7.7.2). A given
# entry was merged into the default one with the same value, which validation then removed.
replace_once([=[
/**
 * @brief Merge a source sibling into target siblings.
]=] [=[
/* Remove the default entries of a leaf-list from the target if a given one is merged. */
static void
cam_replace_defaults(struct lyd_node **first_trg, const struct lyd_node *src)
{
    const struct lyd_node *iter;
    struct lyd_node *next, *trg;

    LY_LIST_FOR(src, iter) {
        if (iter->schema != src->schema) {
            return;
        } else if (!(iter->flags & LYD_DEFAULT)) {
            break;
        }
    }
    if (!iter || lyd_find_sibling_schema(*first_trg, src->schema, &trg)) {
        return;
    }
    for ( ; trg && (trg->schema == src->schema); trg = next) {
        next = trg->next;
        if (trg->flags & LYD_DEFAULT) {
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

/* Whether the target has given data in place of a default node: entries of the same leaf-list
 * or nodes of another case. */
static ly_bool
cam_has_given(const struct lyd_node *siblings, const struct lysc_node *schema)
{
    const struct lyd_node *iter;

    if ((schema->nodetype != LYS_LEAFLIST) && !(schema->parent && (schema->parent->nodetype == LYS_CASE))) {
        return 0;
    }
    LY_LIST_FOR(siblings, iter) {
        if (iter->schema && !(iter->flags & LYD_DEFAULT) &&
                (((iter->schema == schema) && (schema->nodetype == LYS_LEAFLIST)) || cam_other_case(iter->schema, schema))) {
            return 1;
        }
    }
    return 0;
}

/* Get the hints of an unknown node with the value of another one. As long as there are other
 * entries of an array, it stays one of them. Without a type, as in LYB data, it is a string. */
static uint32_t
cam_merge_hints(const struct lyd_node_opaq *trg, const struct lyd_node_opaq *src)
{
    const struct lyd_node *neighbors[] = {trg->prev->next ? trg->prev : NULL, trg->next};
    const struct lyd_node_opaq *opaq;
    const uint32_t array = LYD_NODEHINT_LIST | LYD_NODEHINT_LEAFLIST;
    uint32_t i, hints;

    for (i = 0; i < 2; ++i) {
        opaq = (const struct lyd_node_opaq *)neighbors[i];
        /* like the JSON printer */
        if (opaq && !opaq->schema && (opaq->name.name == trg->name.name) && (opaq->name.prefix == trg->name.prefix)) {
            break;
        }
    }
    if (i == 2) {
        return src->hints;
    }
    hints = (src->hints == LYD_HINT_DATA) ? LYD_VALHINT_STRING : src->hints & ~array;
    if ((trg->hints != LYD_HINT_DATA) && (trg->hints & array)) {
        hints |= (trg->child || src->child || (src->hints & LYD_NODEHINT_LIST)) ? LYD_NODEHINT_LIST : LYD_NODEHINT_LEAFLIST;
    }
    return hints;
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
            cam_has_given(*first_trg, sibling_src->schema)) {
        return LY_SUCCESS;
    }
    if (sibling_src->schema && (sibling_src->schema->nodetype == LYS_LEAFLIST) &&
            (!sibling_src->prev->next || (sibling_src->prev->schema != sibling_src->schema))) {
        cam_replace_defaults(first_trg, sibling_src);
    }
    if (!sibling_src->schema) {
]=])
replace_once([=[
    } else if (sibling_src->schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) {
        /* try to find the exact instance */
        r = lyd_find_sibling_first(*first_trg, sibling_src, &match_trg);
]=] [=[
    } else if (lysc_is_dup_inst_list(sibling_src->schema)) {
        r = cam_find_pair(*first_trg, sibling_src, CAM_COMPARE_GIVEN | CAM_COMPARE_UNSETTLED, dup_inst, &match_trg);
    } else if (sibling_src->schema->nodetype & (LYS_LIST | LYS_LEAFLIST)) {
        /* try to find the exact instance */
        r = cam_find_entry(*first_trg, sibling_src, CAM_COMPARE_UNSETTLED, &match_trg);
]=])
replace_once([=[
    if (match_trg) {
        /* update match as needed */
]=] [=[
    if (lysc_is_dup_inst_list(sibling_src->schema)) {
        /* each entry has its own match */
    } else if (match_trg) {
        /* update match as needed */
]=])
replace_once("                opaq_trg->hints = opaq_src->hints;" "                opaq_trg->hints = cam_merge_hints(opaq_trg, opaq_src);")
# If two values can be the same, the one of the target can already have its type.
replace_once([=[
            /* update value */
            r = lyd_change_term_val(match_trg, &((struct lyd_node_term *)sibling_src)->value, 0,
                    sibling_src->flags & LYD_DEFAULT);
]=] [=[
            /* update value */
            r = lyd_change_term_val(match_trg, lyd_compare_single(match_trg, sibling_src, CAM_COMPARE_UNSETTLED) ?
                    &((struct lyd_node_term *)sibling_src)->value : &((struct lyd_node_term *)match_trg)->value, 0,
                    sibling_src->flags & LYD_DEFAULT);
]=])
replace_once("(match_trg->schema->nodetype & LYS_ANYDATA) && lyd_compare_single(sibling_src, match_trg, 0)) {"
             "(match_trg->schema->nodetype & LYS_ANYDATA) &&
                lyd_compare_single(sibling_src, match_trg, CAM_COMPARE_UNSETTLED)) {")
# A merge changes the target, so also the source if they are the same nodes.
replace_once([=[
        /* nothing to merge */
        return LY_SUCCESS;
    }
]=] [=[
        /* nothing to merge */
        return LY_SUCCESS;
    }
    if (*target && (lyd_first_sibling(*target) == lyd_first_sibling(source))) {
        return LY_SUCCESS;
    }
]=])
file(WRITE "${parser}" "${source}")

# A diff names the entry before a new or moved one by its keys or its value, and applying it
# looked for these as values of the first type that accepts them. In a union, that can be
# another entry or none. The text has no form in a predicate if a key has both quotes, and an
# empty value means the first place. Add the position of the entry before in these cases.
set(diff "${directory}/diff.c")
file(SHA256 "${diff}" digest)
if(NOT digest STREQUAL "56a9cf5a05341b078afab39ad701fe866ab3063b438ab1b52bc4bee65cad5e18")
    message(FATAL_ERROR "Review the libyang diff workaround for this version")
endif()
file(READ "${diff}" source)
replace_once([=[
#include "tree_schema_internal.h"

#define LOGERR_META]=] [=[
#include "tree_schema_internal.h"
#include "xpath.h"

#define LOGERR_META]=])
replace_once([=[
/**
 * @brief Create diff metadata for a nested user-ordered node with the effective operation "create".
]=] [=[
/* Whether a predicate cannot have the keys of an entry, because one has both quotes. */
static ly_bool
cam_no_predicate(const struct lyd_node *entry)
{
    const struct lyd_node *key;
    const char *value;

    if (entry->schema->nodetype != LYS_LIST) {
        return 0;
    }
    for (key = lyd_child(entry); key && lysc_is_key(key->schema); key = key->next) {
        value = lyd_get_value(key);
        LY_CHECK_RET(strchr(value, '\'') && strchr(value, '"'), 1);
    }
    return 0;
}

/* Whether a search for the text of an entry finds another one or none. */
static ly_bool
cam_needs_position(const struct lyd_node *entry)
{
    const struct lysc_node *schema = entry->schema;
    const struct lyd_node *key;
    struct lyd_node *found = NULL;
    char *keys = NULL;
    size_t buflen = 0, bufused = 0;
    uint32_t *prev_lo, temp_lo = 0;
    ly_bool other;
    LY_ERR rc;

    if (schema->nodetype == LYS_LEAFLIST) {
        LY_CHECK_RET(!lyd_get_value(entry)[0], 1);
        key = entry;
    } else {
        LY_CHECK_RET(cam_no_predicate(entry), 1);
        key = lyd_child(entry);
    }
    for ( ; key && (((const struct lyd_node_term *)key)->value.realtype->basetype != LY_TYPE_UNION); key = key->next) {
        LY_CHECK_RET(!lysc_is_key(key->schema) || !key->next || !lysc_is_key(key->next->schema), 0);
    }
    LY_CHECK_RET(!key, 0);

    prev_lo = ly_temp_log_options(&temp_lo);
    if (schema->nodetype == LYS_LEAFLIST) {
        rc = lyd_create_term(schema, NULL, lyd_get_value(entry), strlen(lyd_get_value(entry)) * 8, 0, 1, NULL,
                LY_VALUE_JSON, NULL, LYD_HINT_DATA, NULL, &found);
    } else {
        rc = lyd_path_list_predicate(entry, &keys, &buflen, &bufused, 0);
        rc = rc ? rc : lyd_create_list2(schema, keys, strlen(keys), 1, &found);
        free(keys);
    }
    ly_temp_log_options(prev_lo);
    other = rc || lyd_compare_single(entry, found, 0);
    lyd_free_tree(found);
    return other;
}

static void lyd_diff_find_meta(const struct lyd_node *node, const char *name, struct lyd_meta **meta, struct lyd_attr **attr);

/* Add the position of the node before a nested user-ordered node. */
static LY_ERR
cam_add_nested_position(struct lyd_node *node)
{
    const struct lyd_node *iter;
    struct lyd_meta *meta = NULL;
    uint32_t count = 0;
    char pos[LY_NUMBER_MAXLEN];

    /* count only from the last entry that has a position */
    for (iter = node->prev; !meta && iter->next && (iter->schema == node->schema); iter = iter->prev) {
        lyd_diff_find_meta(iter, "position", &meta, NULL);
        ++count;
    }
    sprintf(pos, "%" PRIu32, count + (meta ? (uint32_t)strtoul(lyd_get_meta_value(meta), NULL, 10) : 0));
    return lyd_new_meta(NULL, node, NULL, "yang:position", pos, LYD_NEW_VAL_STORE_ONLY, NULL);
}

/**
 * @brief Create diff metadata for a nested user-ordered node with the effective operation "create".
]=])
replace_once([=[
        meta_name = "yang:key";

        if (node->prev->next && (node->prev->schema == node->schema)) {
            LY_CHECK_GOTO(rc = lyd_path_list_predicate(node->prev, &dyn, &buflen, &bufused, 0), cleanup);
]=] [=[
        meta_name = "yang:key";

        if (node->prev->next && (node->prev->schema == node->schema)) {
            if (cam_needs_position(node->prev)) {
                LY_CHECK_GOTO(rc = cam_add_nested_position(node), cleanup);
            }
            if (cam_no_predicate(node->prev)) {
                goto cleanup;
            }
            LY_CHECK_GOTO(rc = lyd_path_list_predicate(node->prev, &dyn, &buflen, &bufused, 0), cleanup);
]=])
replace_once([=[
        if (node->prev->next && (node->prev->schema == node->schema)) {
            meta_val = lyd_get_value(node->prev);
]=] [=[
        if (node->prev->next && (node->prev->schema == node->schema)) {
            if (cam_needs_position(node->prev)) {
                LY_CHECK_GOTO(rc = cam_add_nested_position(node), cleanup);
            }
            meta_val = lyd_get_value(node->prev);
]=])
replace_once("            (lysc_is_dup_inst_list(node->schema) && position) || key);" "            position || key);")
replace_once("            (lysc_is_dup_inst_list(node->schema) && position && orig_position) || (key && orig_key));"
             "            ((position || key) && (orig_position || orig_key)));")

# Entries whose keys are not settled yet are looked up like in a merge.
replace_once("        if (lyd_find_sibling_first(siblings, parent, &match)) {"
             "        if (cam_find_entry(siblings, parent, 0, &match)) {")
replace_once("        r = lyd_find_sibling_first(siblings, target, match);"
             "        r = cam_find_entry(siblings, target, options, match);")
replace_once("lyd_diff_find_match(const struct lyd_node *siblings, const struct lyd_node *target, ly_bool defaults,"
             "lyd_diff_find_match(const struct lyd_node *siblings, const struct lyd_node *target, uint16_t options,")
replace_once(" * @param[in] defaults Whether to consider (or ignore) default values."
             " * @param[in] options Diff options, of which the ones for default values and unsettled types matter.")
replace_once("    if (*match && ((*match)->flags & LYD_DEFAULT) && !defaults) {"
             "    if (*match && ((*match)->flags & LYD_DEFAULT) && !(options & LYD_DIFF_DEFAULTS)) {")
replace_once([=[
/**
 * @brief Perform diff for all siblings at certain depth, recursively.
]=] [=[
/* Find the node to compare another one with. Both directions of a diff must use the same pairs
 * of state entries, which are all in the table of the second tree. */
static LY_ERR
cam_find_compared(const struct lyd_node *siblings, const struct lyd_node *target, uint16_t options,
        struct ly_ht **dup_inst, struct ly_ht **pairs, struct lyd_node **match)
{
    if (!lysc_is_dup_inst_list(target->schema)) {
        return lyd_diff_find_match(siblings, target, options, dup_inst, match);
    }
    LY_CHECK_RET(cam_find_pair(siblings, target, (options & CAM_COMPARE_UNSETTLED) |
            ((options & LYD_DIFF_DEFAULTS) ? 0 : CAM_COMPARE_GIVEN), pairs, match));
    if (*match && ((*match)->flags & LYD_DEFAULT) && !(options & LYD_DIFF_DEFAULTS)) {
        /* ignore default nodes */
        *match = NULL;
    }
    return LY_SUCCESS;
}

/**
 * @brief Perform diff for all siblings at certain depth, recursively.
]=])
replace_once("lyd_diff_find_match(second, iter_first, options & LYD_DIFF_DEFAULTS, &dup_inst_second,"
             "cam_find_compared(second, iter_first, options, &dup_inst_second, &dup_inst_second,")
replace_once("lyd_diff_find_match(first, iter_second, options & LYD_DIFF_DEFAULTS, &dup_inst_first,"
             "cam_find_compared(first, iter_second, options, &dup_inst_first, &dup_inst_second,")
replace_once("            if (lyd_compare_single(first, second, 0)) {"
             "            if (lyd_compare_single(first, second, options & CAM_COMPARE_UNSETTLED)) {")
replace_once("        if (lyd_compare_single(second, userord_item->inst[second_pos], comp_opts)) {"
             "        if ((first_pos > second_pos) && (lysc_is_dup_inst_list(schema) ||
                lyd_compare_single(second, userord_item->inst[second_pos], comp_opts))) {")
foreach(place IN ITEMS "CREATE;second_pos" "DELETE;first_pos")
    list(GET place 0 op)
    list(GET place 1 pos)
    replace_once("    if ((schema->nodetype == LYS_LIST) && !lysc_is_dup_inst_list(schema) &&
            ((*op == LYD_DIFF_OP_REPLACE) || (*op == LYD_DIFF_OP_${op}))) {"
                 "    if ((schema->nodetype == LYS_LIST) && !lysc_is_dup_inst_list(schema) &&
            ((*op == LYD_DIFF_OP_REPLACE) || (*op == LYD_DIFF_OP_${op})) &&
            !(${pos} && cam_no_predicate(userord_item->inst[${pos} - 1]))) {")
    replace_once("    if (lysc_is_dup_inst_list(schema) && ((*op == LYD_DIFF_OP_REPLACE) || (*op == LYD_DIFF_OP_${op}))) {"
                 "    if (((*op == LYD_DIFF_OP_REPLACE) || (*op == LYD_DIFF_OP_${op})) && (lysc_is_dup_inst_list(schema) ||
            (${pos} && cam_needs_position(userord_item->inst[${pos} - 1])))) {")
endforeach()
# A diff starts with another node if the first one moves behind it.
replace_once([=[
            if (elem != diff_parent) {
                LY_CHECK_RET(lyd_insert_after(elem, diff_parent));
]=] [=[
            if (elem != diff_parent) {
                if (*diff == diff_parent) {
                    *diff = diff_parent->next;
                }
                LY_CHECK_RET(lyd_insert_after(elem, diff_parent));
]=])
# These errors ended the comparison without being reported.
foreach(call IN ITEMS "r = lyd_diff_attrs(iter_first, match_second, options, &op, &orig_default, &orig_value);"
        "&value, &orig_value, &key, &orig_key, &position, &orig_position);")
    replace_once("${call}
            if (r && (r != LY_ENOT)) {"
                 "${call}
            if (r && (r != LY_ENOT)) {
                rc = r;")
endforeach()

# Apply a diff. An unknown node has no metadata.
replace_once([=[
/**
 * @brief Insert a diff node into a data tree.
]=] [=[
/* The entry of an ordered-by user list that was placed last, and the last one with a known
 * position. In a diff, the next one comes after it, so its place is found without counting from
 * the first entry each time. */
struct cam_place {
    const struct lyd_node *node;
    const struct lyd_node *counted;
    uint32_t pos;
};

/* Whether an entry has the text that a diff names it with, if there is one. */
static LY_ERR
cam_is_named(const struct lyd_node *entry, const char *text, ly_bool *same)
{
    char *keys = NULL;
    size_t buflen = 0, bufused = 0;
    LY_ERR rc = LY_SUCCESS;

    if (!text) {
        *same = 1;
    } else if (entry->schema->nodetype == LYS_LEAFLIST) {
        *same = !strcmp(lyd_get_value(entry), text);
    } else {
        rc = lyd_path_list_predicate(entry, &keys, &buflen, &bufused, 0);
        *same = !rc && !strcmp(keys, text);
        free(keys);
    }
    return rc;
}

/* Find the entry to insert another one after. If a diff has its position, a search for the text
 * does not find it. In the position, there can be another entry if the data differs from that
 * of the diff, so then take one that has the text, but that the search does not find either. */
static LY_ERR
cam_find_anchor(const struct lyd_node *first, const struct lyd_node *node, const char *text, uint32_t pos,
        struct cam_place *place, struct lyd_node **anchor)
{
    const struct lysc_node *schema = node->schema, *key;
    struct lyd_node *iter, *found = NULL;
    ly_bool same, changes;
    LY_ERR rc;

    *anchor = NULL;
    if (text && (text[0] || !pos)) {
        rc = lyd_find_sibling_val(first, schema, text, 0, &found);
        LY_CHECK_RET(rc && (rc != LY_ENOTFOUND), rc);
        if (found && !pos && (found->flags & LYD_DEFAULT) && place->node && (place->node->schema == schema) &&
                !strcmp(lyd_get_value(place->node), text)) {
            /* the given entry with the value of a default one */
            found = (struct lyd_node *)place->node;
        }
    }
    if (pos) {
        if (!place->counted || (place->counted->schema != schema) || (place->pos > pos)) {
            lyd_find_sibling_val(first, schema, NULL, 0, &iter);
            place->counted = iter;
            place->pos = 1;
        }
        for (iter = (struct lyd_node *)place->counted; iter && (iter->schema == schema) && (place->pos < pos);
                iter = iter->next) {
            place->counted = iter->next;
            ++place->pos;
        }
        if (iter && (iter->schema == schema) && (iter != node) && (iter != found)) {
            LY_CHECK_RET(cam_is_named(iter, text, &same));
            *anchor = same ? iter : NULL;
        }
        LY_CHECK_RET(*anchor, LY_SUCCESS);
        LY_CHECK_RET(!text, LY_ENOTFOUND);
    } else if (found) {
        *anchor = found;
        return LY_SUCCESS;
    }

    /* validation can give the entry a type that the search does not expect, or the other way round */
    changes = (schema->nodetype == LYS_LEAFLIST) && cam_can_change(((const struct lysc_node_leaflist *)schema)->type);
    for (key = lysc_node_child(schema); key && lysc_is_key(key); key = key->next) {
        changes |= cam_can_change(((const struct lysc_node_leaf *)key)->type);
    }
    LY_CHECK_RET(!pos && !changes, LY_ENOTFOUND);
    LYD_LIST_FOR_INST(first, schema, iter) {
        if ((iter != node) && (iter != found)) {
            LY_CHECK_RET(cam_is_named(iter, text, &same));
            if (same) {
                *anchor = iter;
                return LY_SUCCESS;
            }
        }
    }
    *anchor = changes ? found : NULL;
    return *anchor ? LY_SUCCESS : LY_ENOTFOUND;
}

/* Find the entry that a node of a diff changes. Of several equal ones, it is the one in the
 * place that the diff has for it. Without a place, only the default flag changes. */
static LY_ERR
cam_find_applied(const struct lyd_node *first, const struct lyd_node *diff_node, struct ly_ht **dup_inst,
        struct lyd_node **match)
{
    const uint32_t options = LYD_COMPARE_FULL_RECURSION | CAM_COMPARE_GIVEN;
    struct lyd_meta *meta;
    struct lyd_node *iter;
    uint32_t pos;
    LY_ERR rc;

    if (!diff_node->schema || !lysc_is_dup_inst_list(diff_node->schema)) {
        return lyd_diff_find_match(first, diff_node, 1, dup_inst, match);
    }
    lyd_diff_find_meta(diff_node, "orig-position", &meta, NULL);
    if (!meta && (diff_node->schema->nodetype == LYS_LIST)) {
        return lyd_diff_find_match(first, diff_node, 1, dup_inst, match);
    }

    pos = meta ? strtoul(lyd_get_meta_value(meta), NULL, 10) : 0;
    LYD_LIST_FOR_INST(first, diff_node->schema, iter) {
        if (meta ? !pos-- : ((iter->flags ^ diff_node->flags) & LYD_DEFAULT) &&
                !lyd_compare_single(iter, diff_node, options)) {
            break;
        }
    }
    if (iter && (iter->schema == diff_node->schema) && !lyd_compare_single(iter, diff_node, options)) {
        *match = iter;
        return LY_SUCCESS;
    }
    /* the data differs from that of the diff */
    rc = lyd_find_sibling_first(first, diff_node, match);
    return (rc == LY_ENOTFOUND) ? LY_SUCCESS : rc;
}

/**
 * @brief Insert a diff node into a data tree.
]=])
replace_once([=[
 * the user-ordered instance will be inserted at the first position.
 * @return err_info, NULL on success.
]=] [=[
 * the user-ordered instance will be inserted at the first position.
 * @param[in] position Position of the anchor if its key or value may not be enough, otherwise 0.
 * @param[in,out] place Last placed instance.
 * @return err_info, NULL on success.
]=])
replace_once([=[
lyd_diff_insert(struct lyd_node **first_node, struct lyd_node *parent_node, struct lyd_node *new_node,
        const char *userord_anchor)
]=] [=[
lyd_diff_insert(struct lyd_node **first_node, struct lyd_node *parent_node, struct lyd_node *new_node,
        const char *userord_anchor, uint32_t position, struct cam_place *place)
]=])
replace_once([=[
        /* simply insert into parent, no other children */
        if (userord_anchor) {
]=] [=[
        /* simply insert into parent, no other children */
        if (userord_anchor || position) {
]=])
replace_once([=[
    if (userord_anchor) {
        /* find the anchor sibling */
]=] [=[
    if (userord_anchor || position) {
        /* find the anchor sibling */
]=])
replace_once("            ret = lyd_find_sibling_val(*first_node, new_node->schema, userord_anchor, 0, &anchor);"
             "            ret = cam_find_anchor(*first_node, new_node, userord_anchor, position, place, &anchor);")
replace_once([=[
        if (*first_node == new_node) {
            *first_node = anchor;
        }
    } else {
]=] [=[
        if (*first_node == new_node) {
            *first_node = anchor;
        }
        place->node = new_node;
        if (place->counted == anchor) {
            place->counted = new_node;
            ++place->pos;
        }
    } else {
]=])
replace_once([=[
            LY_CHECK_RET(lyd_insert_sibling(*first_node, new_node, first_node));
        }
    }
]=] [=[
            LY_CHECK_RET(lyd_insert_sibling(*first_node, new_node, first_node));
        }
        place->node = place->counted = new_node;
        place->pos = 1;
    }
]=])
replace_once([=[
    mod = ly_ctx_get_module_implemented(LYD_CTX(node), "yang");
    assert(mod);

    /* go through all the metadata */
]=] [=[
    if (!diff_node->schema) {
        return LY_SUCCESS;
    }

    mod = ly_ctx_get_module_implemented(LYD_CTX(node), "yang");
    assert(mod);

    /* go through all the metadata */
]=])
replace_once([=[
 * @param[in,out] dup_inst Duplicate instance cache for all @p diff_node siblings.
 * @return LY_ERR value.
 */
static LY_ERR
lyd_diff_apply_r(struct lyd_node **first_node, struct lyd_node *parent_node, const struct lyd_node *diff_node,
        lyd_diff_cb diff_cb, void *cb_data, struct ly_ht **dup_inst)
{
]=] [=[
 * @param[in,out] dup_inst Duplicate instance cache for all @p diff_node siblings.
 * @param[in,out] place Last placed instance of a user-ordered list among all @p diff_node siblings.
 * @return LY_ERR value.
 */
static LY_ERR
lyd_diff_apply_r(struct lyd_node **first_node, struct lyd_node *parent_node, const struct lyd_node *diff_node,
        lyd_diff_cb diff_cb, void *cb_data, struct ly_ht **dup_inst, struct cam_place *place)
{
    struct cam_place child_place = {0};
    uint32_t position = 0;
]=])
replace_once([=[
        meta = lyd_find_meta(diff_node->meta, NULL, meta_str);
        LY_CHECK_ERR_RET(!meta, LOGERR_META(ctx, meta_str, diff_node), LY_EINVAL);
        str_val = lyd_get_meta_value(meta);

        /* insert/move the node */
        if (str_val[0]) {
            r = lyd_diff_insert(first_node, parent_node, match, str_val);
        } else {
            r = lyd_diff_insert(first_node, parent_node, match, NULL);
        }
]=] [=[
        if (!lysc_is_dup_inst_list(diff_node->schema)) {
            lyd_diff_find_meta(diff_node, "position", &meta, NULL);
            position = meta ? strtoul(lyd_get_meta_value(meta), NULL, 10) : 0;
        }
        meta = lyd_find_meta(diff_node->meta, NULL, meta_str);
        LY_CHECK_ERR_RET(!meta && !position, LOGERR_META(ctx, meta_str, diff_node), LY_EINVAL);
        str_val = meta ? lyd_get_meta_value(meta) : NULL;

        /* insert/move the node */
        if (position || str_val[0]) {
            r = lyd_diff_insert(first_node, parent_node, match, str_val, position, place);
        } else {
            r = lyd_diff_insert(first_node, parent_node, match, NULL, 0, place);
        }
]=])
replace_once([=[
                *first_node = (*first_node)->next;
            }
            lyd_free_tree(match);
]=] [=[
                *first_node = (*first_node)->next;
            }
            place->node = place->counted = NULL;
            if (lysc_is_dup_inst_list(match->schema)) {
                /* it can have the node */
                lyd_dup_inst_free(*dup_inst);
                *dup_inst = NULL;
            }
            lyd_free_tree(match);
]=])
# State data can have equal entries. The cache of these does not know which ones stay in place.
set(find "LY_CHECK_RET(lyd_diff_find_match(*first_node, diff_node, 1, dup_inst, &match));")
string(REPLACE "${find}" "LY_CHECK_RET(cam_find_applied(*first_node, diff_node, dup_inst, &match));" source "${source}")
# An entry that moves can also become a given one.
replace_once([=[
            if (op == LYD_DIFF_OP_CREATE) {
                lyd_free_tree(match);
            }
            return r;
        }
]=] [=[
            if (op == LYD_DIFF_OP_CREATE) {
                lyd_free_tree(match);
            }
            return r;
        }
        if (match->schema->nodetype == LYS_LEAFLIST) {
            match->flags = (match->flags & ~LYD_DEFAULT) | (diff_node->flags & LYD_DEFAULT);
        }
]=])
# A moved state entry keeps its nodes, of which the types or implicit ones can differ.
replace_once([=[
        LY_CHECK_RET(diff_cb(diff_node, match, cb_data));
    }
]=] [=[
        LY_CHECK_RET(diff_cb(diff_node, match, cb_data));
    }
    if ((op == LYD_DIFF_OP_REPLACE) && lysc_is_dup_inst_list(diff_node->schema)) {
        return LY_SUCCESS;
    }
]=])
# The text of a value is not enough to give it another type of a union.
replace_once("                r = lyd_change_term(match, lyd_get_value(diff_node));"
             "                r = lyd_change_term_val(match, &((struct lyd_node_term *)diff_node)->value, 0, 0);")
replace_once("diff_child, diff_cb, cb_data, &child_dup_inst);" "diff_child, diff_cb, cb_data, &child_dup_inst,
                &child_place);")
replace_once([=[
    const struct lyd_node *root;
    struct ly_ht *dup_inst = NULL;
    LY_ERR ret = LY_SUCCESS;

    LY_LIST_FOR(diff, root) {
        if (mod && (lyd_owner_module(root) != mod)) {
            /* skip data nodes from different modules */
            continue;
        }

        /* apply relevant nodes from the diff datatree */
        ret = lyd_diff_apply_r(data, NULL, root, diff_cb, cb_data, &dup_inst);
]=] [=[
    const struct lyd_node *root;
    struct ly_ht *dup_inst = NULL;
    struct cam_place place = {0};
    LY_ERR ret = LY_SUCCESS;

    LY_LIST_FOR(diff, root) {
        if (mod && (lyd_owner_module(root) != mod)) {
            /* skip data nodes from different modules */
            continue;
        }

        /* apply relevant nodes from the diff datatree */
        ret = lyd_diff_apply_r(data, NULL, root, diff_cb, cb_data, &dup_inst, &place);
]=])
# Merge looks for conflicts with a diff, in which values that can be the same are.
string(APPEND source [=[

LY_ERR
cam_diff_merge(const struct lyd_node *target, const struct lyd_node *source, struct lyd_node **diff)
{
    return lyd_diff(target, source, CAM_COMPARE_UNSETTLED, 0, diff);
}
]=])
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
# The hash of equal nodes is the same, so use the one of the pointer to tell them apart.
replace_once([=[
LY_ERR
lyd_dup_inst_next(struct lyd_node **inst, struct ly_ht **dup_inst_ht)
]=] [=[
/* Get the set that starts with a node, or add it. */
struct lyd_dup_inst *
cam_get_item(struct ly_ht **items, const struct lyd_node *node)
{
    uint32_t hash = lyht_hash((const char *)&node, sizeof node);
    struct lyd_dup_inst **found, *item;

    if (!*items) {
        *items = lyht_new(2, sizeof item, lyht_dup_inst_ht_equal_cb, NULL, 1);
        LY_CHECK_RET(!*items, NULL);
    } else if (!lyht_find(*items, &node, hash, (void **)&found)) {
        return *found;
    }

    item = calloc(1, sizeof *item);
    LY_CHECK_RET(!item, NULL);
    if (ly_set_new(&item->set) || ly_set_add(item->set, node, 1, NULL) || lyht_insert(*items, &item, hash, NULL)) {
        ly_set_free(item->set, NULL);
        free(item);
        return NULL;
    }
    return item;
}

LY_ERR
lyd_dup_inst_next(struct lyd_node **inst, struct ly_ht **dup_inst_ht)
]=])
replace_once("!lysc_value_cmp(node->schema, node, &llist->dflts[u], lyd_get_value(node))" "cam_has_default(node, &llist->dflts[u])")
# A default that becomes a given node is a new one, so no validation has found its condition
# true or accepted its case. Otherwise the next one can remove it, and reports nothing.
replace_once([=[
    while (parent && (parent->flags & LYD_DEFAULT)) {
        parent->flags &= ~LYD_DEFAULT;
]=] [=[
    while (parent && (parent->flags & LYD_DEFAULT)) {
        parent->flags &= ~(LYD_DEFAULT | LYD_WHEN_TRUE);
        parent->flags |= LYD_NEW;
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
# The name of an annotation always has its module (RFC 7952 section 5.2.1).
replace_once("json_print_member2(pctx, &node->node, attr->format, &attr->name, 0);" "json_print_member2(pctx, NULL, attr->format, &attr->name, 0);")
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
    LY_LIST_FOR(node, iter) {
        PRINT_COMMA;
        if (iter->schema && ((iter->flags]=] [=[
    LY_LIST_FOR(node, iter) {
        if (!matching_node(node, iter)) {
            break;
        } else if (cam_only_root(pctx, iter) ? (iter != pctx->root) : !lyd_node_should_print(iter, pctx->options)) {
            continue;
        }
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
