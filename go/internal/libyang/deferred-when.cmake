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

# A parent whose when becomes false can still have pending descendants.
# Drop the descendants before freeing them, retaining traversal order.
replace_once([=[
                assert(0 && "Please contact libyang support with the use-case that triggered this assert.");
                // ly_set_rm_index(node_when, idx, NULL);
]=] [=[
                ly_set_rm_index_ordered(node_when, idx, NULL);
]=])

# Opaque children have no schema or typed value to remove from the queue.
replace_once("            if ((iter->schema->nodetype & LYD_NODE_TERM) &&"
             "            if (iter->schema && (iter->schema->nodetype & LYD_NODE_TERM) &&")

# The pinned engine uses LYD_WHEN_TRUE both for XPath visibility and as
# permission to remove a default or previously valid node. While conditions
# are pending save the latter separately using a private, unused node flag.
replace_once([=[
static LY_ERR
lyd_validate_unres_when(struct lyd_node **tree, const struct lys_module *mod, struct ly_set *node_when,
        uint32_t val_opts, uint32_t xpath_options, struct ly_set *node_types, struct lyd_node **diff)
]=] [=[
#define CAM_PREVIOUS_WHEN 0x10u

static LY_ERR
lyd_validate_unres_when(struct lyd_node **tree, const struct lys_module *mod, struct ly_set *node_when,
        uint32_t val_opts, uint32_t xpath_options, struct ly_set *node_types, struct ly_set *meta_types, struct lyd_node **diff)
]=])
replace_once([=[
        /* evaluate all when expressions that affect this node's existence */
]=] [=[
        /* A disabled ancestor removes even a newly supplied child. */
        const struct lyd_node *ancestor = node->parent;
        while (ancestor && !(ancestor->flags & CAM_PREVIOUS_WHEN)) {
            ancestor = ancestor->parent;
        }
        if (ancestor) {
            continue;
        }

        /* evaluate all when expressions that affect this node's existence */
]=])
replace_once([=[
                if (node->flags & LYD_WHEN_TRUE) {
                    /* autodelete */
]=] [=[
                if (node->flags & (LYD_WHEN_TRUE | CAM_PREVIOUS_WHEN)) {
                    /* Drop pending annotations before their owners disappear. */
                    for (uint32_t j = meta_types ? meta_types->count : 0; j; --j) {
                        struct lyd_meta *meta = meta_types->objs[j - 1];
                        for (ancestor = meta->parent; ancestor; ancestor = ancestor->parent) {
                            if (ancestor == node) {
                                ly_set_rm_index(meta_types, j - 1, NULL);
                                break;
                            }
                        }
                    }
                    /* autodelete */
]=])
replace_once("                node->flags |= LYD_WHEN_TRUE;"
             "                node->flags = (node->flags & ~CAM_PREVIOUS_WHEN) | LYD_WHEN_TRUE;")
replace_once("node_when, val_opts, when_xp_opts, node_types, diff);"
             "node_when, val_opts, when_xp_opts, node_types, meta_types, diff);")

# Operation queues can also stop making progress. A cycle through a
# descendant selector need not have been caught by the schema compiler.
replace_once([=[
            /* there could have been no cyclic when dependencies, checked during compilation */
            assert((rc == LY_EVALID) && (val_opts & LYD_VALIDATE_MULTI_ERROR));

            /* when condition was validated and it is not satisfied, error printed, if kept in the set the following
             * unres (for the next module) can fail this assert */
]=] [=[
            if (!rc && !(val_opts & LYD_VALIDATE_OPERATIONAL)) {
                LOGERR(LYD_CTX(node_when->dnodes[0]), LY_EINCOMPLETE, "Unresolved when condition on %s.",
                        node_when->dnodes[0]->schema->name);
                rc = LY_EINCOMPLETE;
                goto cleanup;
            }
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
    for (i = 0; i < node_when.count; ++i) {
        iter = node_when.dnodes[i];
        if (iter->flags & LYD_WHEN_TRUE) {
            iter->flags = (iter->flags & ~LYD_WHEN_TRUE) | CAM_PREVIOUS_WHEN;
        }
    }

    uint32_t before;
    do {
        before = node_when.count;
        r = lyd_validate_unres_when(tree, NULL, &node_when, val_opts, 0, &node_types, &meta_types, diff);
        LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
    } while (node_when.count && (node_when.count < before));

    if (node_when.count && !rc && !(val_opts & LYD_VALIDATE_OPERATIONAL)) {
        LOGERR(ctx, LY_EINCOMPLETE, "Unresolved when condition on %s.", node_when.dnodes[0]->schema->name);
        rc = LY_EINCOMPLETE;
        goto cleanup;
    }
    ly_set_clean(&node_when, cam_restore_when);
    r = lyd_validate_unres(tree, NULL, LYD_TYPE_DATA_YANG, NULL, 0, &node_types, &meta_types, NULL, val_opts, diff);
    LY_VAL_ERR_GOTO(r, rc = r, val_opts, cleanup);
]=])
# Restore provisional visibility before continuing after recoverable errors,
# and also on every early exit. Only unresolved nodes remain in the set.
replace_once([=[
LY_ERR
lyd_validate(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx, uint32_t val_opts,
]=] [=[
static void
cam_restore_when(void *ptr)
{
    struct lyd_node *node = ptr;

    if (node->flags & CAM_PREVIOUS_WHEN) {
        node->flags = (node->flags & ~CAM_PREVIOUS_WHEN) | LYD_WHEN_TRUE;
    }
}

LY_ERR
lyd_validate(struct lyd_node **tree, const struct lys_module *module, const struct ly_ctx *ctx, uint32_t val_opts,
]=])
replace_once([=[
    ly_set_erase(&node_when, NULL);
    ly_set_erase(&node_types, NULL);
    ly_set_erase(&meta_types, NULL);
    ly_set_erase(&ext_val, free);
    ly_set_erase(&mod_set, NULL);
]=] [=[
    ly_set_erase(&node_when, cam_restore_when);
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
# The XPath evaluator needs to know which condition it is resolving.
replace_once([=[
            r = lyxp_eval(LYD_CTX(node), when->cond, schema->module, LY_VALUE_SCHEMA_RESOLVED, when->prefixes,
                    ctx_node, ctx_node, tree, NULL, &xp_set, LYXP_SCHEMA | xpath_opts);
]=] [=[
            r = cam_xpath_eval(LYD_CTX(node), when->cond, schema->module, LY_VALUE_SCHEMA_RESOLVED, when->prefixes,
                    ctx_node, ctx_node, tree, NULL, &xp_set, LYXP_SCHEMA | xpath_opts, when, NULL);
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
    enum lyxp_node_type root_type;          /**< Type of root node. */")
set(eval_args [=[const struct ly_ctx *ctx, const struct lyxp_expr *exp, const struct lys_module *cur_mod,
        LY_VALUE_FORMAT format, void *prefix_data, const struct lyd_node *cur_node, const struct lyd_node *ctx_node,
        const struct lyd_node *tree, const struct lyxp_var *vars, struct lyxp_set *set, uint32_t options]=])
replace_once("LY_ERR lyxp_eval(${eval_args});" "LY_ERR lyxp_eval(${eval_args});

/* Evaluate the expression of a condition, or a part of the expression of another
 * set, which has access to the same nodes. */
LY_ERR cam_xpath_eval(${eval_args},
        const struct lysc_when *when, const struct lyxp_set *caller);

struct lyd_value;
struct lyd_value_union;
struct lysc_type_leafref;
struct lysc_type_union;
LY_ERR cam_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg, const struct lyxp_set *caller,
        uint32_t options);
LY_ERR cam_union_member(const struct ly_ctx *ctx, const struct lysc_type_union *type, uint32_t index,
        const struct lyd_value_union *value, struct lyd_value *member);
uint32_t cam_union_index(const struct lyd_value_union *value);")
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
replace_once("    rc = xpath_pi_node(set, LYXP_AXIS_CHILD, options);"
             "    rc = xpath_pi_node(set, LYXP_AXIS_CHILD, options | LYXP_IGNORE_WHEN);")
replace_once("    new->cur_node = set->cur_node;"
             "    new->cur_node = set->cur_node;
    new->when = set->when;
    new->when_node = set->when_node;")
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
    set->when_node = caller ? caller->when_node : cur_node;")
replace_once([=[
    LY_CHECK_GOTO(rc = lyxp_eval(set->ctx, val_exp, set->cur_mod, set->format, set->prefix_data, set->cur_node,
            ctx_node, set->tree, NULL, &set2, 0), cleanup);
]=] [=[
    LY_CHECK_GOTO(rc = cam_xpath_eval(set->ctx, val_exp, set->cur_mod, set->format, set->prefix_data, set->cur_node,
            ctx_node, set->tree, NULL, &set2, 0, NULL, set), cleanup);
]=])
# The lookup converts the value to the type of the key, and an empty set to an
# empty string. A comparison with a node does neither.
replace_once([=[
/**
 * @brief Append a simple predicate for the node.
]=] [=[
/* No entry matches a predicate. The functions that compile it never return this
 * code themselves. */
#define CAM_NO_ENTRY LY_EDENIED

/* Whether a search by hash for the text of a key gives the same result as a
 * comparison with each entry. If not, LY_ENOT is returned. A @p literal is equal
 * after the conversion to the type of the key, the text of a node as it is. */
static LY_ERR
cam_check_key(const struct lysc_node *key, const char *str, ly_bool literal)
{
    const struct lysc_type *type = cam_real_type(key);
    struct lysc_type *const *types = (struct lysc_type *const *)&type;
    uint32_t encoding, first = 0, i, count = 1;
    ly_bool stored = 0, equal = 0, any_equal = 0, all_equal = 1, one_type = 1, reference = 0, same;
    char *canon;
    LY_ERR rc;

    if (type->basetype == LY_TYPE_UNION) {
        types = ((const struct lysc_type_union *)type)->types;
        count = LY_ARRAY_COUNT(types);
    } else if (literal) {
        return LY_SUCCESS;
    }

    for (i = 0; i < count; ++i) {
        rc = cam_canonize(key->module->ctx, types[i], key, str, LY_VALUE_JSON, NULL, &canon);
        LY_CHECK_RET(rc == LY_EMEM, rc);
        if (rc) {
            continue;
        }
        same = !strcmp(canon, str);
        free(canon);
        encoding = cam_encoding(types[i]);
        any_equal |= same;
        all_equal &= same;
        reference |= !encoding;
        if (!stored) {
            stored = 1;
            equal = same;
            first = encoding;
        } else if (!first || (encoding != first)) {
            /* an entry can have the text as a value of either type */
            one_type = 0;
        }
    }

    if (!stored) {
        return LY_ENOT;
    } else if (one_type) {
        return (literal || equal) ? LY_SUCCESS : CAM_NO_ENTRY;
    } else if (!literal && !any_equal) {
        return CAM_NO_ENTRY;
    }
    return (all_equal && !reference && (key->nodetype == LYS_LEAF) &&
           cam_encodings(key->parent)) ? LY_SUCCESS : LY_ENOT;
}

/**
 * @brief Append a simple predicate for the node.
]=])
replace_once([=[
    /* cast it into a string */
    LY_CHECK_GOTO(rc = lyxp_set_cast(&set2, LYXP_SET_STRING), cleanup);
]=] [=[
    if ((set2.type == LYXP_SET_NODE_SET) && (set2.used != 1)) {
        rc = set2.used ? LY_ENOT : CAM_NO_ENTRY;
        goto cleanup;
    }
    ly_bool from_node = (set2.type == LYXP_SET_NODE_SET) ||
            ((set2.type == LYXP_SET_STRING) && (set2.format == LY_VALUE_CANON));

    /* cast it into a string */
    LY_CHECK_GOTO(rc = lyxp_set_cast(&set2, LYXP_SET_STRING), cleanup);
    LY_CHECK_GOTO(rc = cam_check_key(pred_node, set2.val.str, !from_node), cleanup);
]=])
replace_once([=[
            if (eval_name_test_try_compile_predicates(exp, tok_idx, scnode, set, &predicates)) {
                /* hashes cannot be used */
                scnode = NULL;
            }
]=] [=[
            r = eval_name_test_try_compile_predicates(exp, tok_idx, scnode, set, &predicates);
            LY_CHECK_ERR_GOTO(r == LY_EMEM, rc = r, cleanup);
            if ((r == CAM_NO_ENTRY) && (set->used == 1)) {
                /* the value can be another one for other parents */
                lyxp_set_free_content(set);
            }
            if (r) {
                /* hashes cannot be used */
                scnode = NULL;
            }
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

static ly_bool
cam_when_hides(const struct lyxp_set *set, const struct lyd_node *node)
{
    const struct lysc_node *schema;

    if (!set->when) {
        return 0;
    }

    /* A missing mandatory node is represented by an opaque dummy. */
    schema = lyd_node_schema(node);
    if (schema && cam_when_governs(set->when, schema)) {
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

/* The value of the first node of an argument, which can be a leaf or metadata,
 * with its type and the element that has it. The document root has no node, and
 * opaque and text nodes have no type. */
static struct lyd_value *
cam_first_value(const struct lyxp_set *set, const struct lyxp_set *arg, const struct lyd_node **node,
        const struct lysc_type **type)
{
    const struct lyxp_set_node *item = arg->val.nodes;
    struct lyd_value *value;

    if (!arg->used) {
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

/* What enum-value() or bit-is-set() reads from a value. */
struct cam_read {
    const char *bit;        /* name of a bit, NULL for the number of an enum */
    long double number;     /* that number, or 1 if the bit is set */
};

static LY_ERR cam_read_first(const struct lyxp_set *set, const struct lyxp_set *arg, uint32_t options,
        struct cam_read *read);

/**
 * @brief Cast nodes recursively to one string @p str.
]=])
replace_once([=[
    if ((set->root_type == LYXP_NODE_ROOT_CONFIG) && node && node->schema && (node->schema->flags & LYS_CONFIG_R)) {
        return LY_SUCCESS;
    }

    if (!node) {
        /* fake container */
]=] [=[
    if ((set->root_type == LYXP_NODE_ROOT_CONFIG) && node && node->schema && (node->schema->flags & LYS_CONFIG_R)) {
        return LY_SUCCESS;
    }
    if (node && cam_when_hides(set, node)) {
        return LY_SUCCESS;
    }

    if (!node) {
        /* fake container */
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
    if (!read->bit && (value->realtype->basetype == LY_TYPE_ENUM)) {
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
 * it gets the content of a value of that member. */
static LY_ERR
cam_deref(struct lyxp_set *set, const struct lyd_node *node, const struct lysc_type *type, struct lyd_value *value,
        uint32_t options, ly_bool *found, struct cam_read *read)
{
    LY_ERR rc = LY_SUCCESS;
    const struct lysc_type_leafref *lref = (const struct lysc_type_leafref *)type;
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    struct ly_set *targets = NULL;
    struct lyd_node *target;
    struct lyd_value member, *used;
    char *errmsg = NULL;
    uint32_t i, index, first = set->used;
    ly_bool inner = 0;

    if (type->basetype == LY_TYPE_LEAFREF) {
        rc = cam_resolve_leafref(lref, node, value, set->tree, &targets, &errmsg, set, options & LYXP_IGNORE_WHEN);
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
        if ((type->basetype == LY_TYPE_INST) && !ly_path_eval(value->target, set->tree, NULL, &target)) {
            rc = cam_add_target(set, target, options);
        }
        *found = (type->basetype != LY_TYPE_INST) || (set->used > first) ||
                !((const struct lysc_type_instanceid *)type)->require_instance;
        if (read) {
            cam_read_value(read, value);
        }
        return rc;
    }

    /* The stored type is only a guess until the value has been validated. The
     * type that LYB has comes first, as in the validation. */
    used = &value->subvalue->value;
    for (i = (value->subvalue->format == LY_VALUE_LYB) ? 0 : 1; i <= LY_ARRAY_COUNT(type_u->types); ++i) {
        index = i ? i - 1 : cam_union_index(value->subvalue);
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
cam_read_first(const struct lyxp_set *set, const struct lyxp_set *arg, uint32_t options, struct cam_read *read)
{
    const struct lyd_node *node;
    const struct lysc_type *type;
    struct lyd_value *value = cam_first_value(set, arg, &node, &type);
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
    LY_CHECK_RET(cam_read_first(set, args[0], options, &read));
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
    if ((value = cam_first_value(set, args[0], &node, &type))) {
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
    LY_CHECK_RET(cam_read_first(set, args[0], options, &read));
    set_fill_number(set, read.number);

]=])
replace_once("            if (!sleaf || !(sleaf->nodetype & LYD_NODE_TERM)) {"
             "            if (!sleaf || !(sleaf->nodetype & LYD_NODE_TERM) || cam_when_hides(set, &leaf->node)) {")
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
    if (!(options & LYXP_IGNORE_WHEN) && (node != set->when_node)) {
        ly_bool pending = !(node->flags & LYD_WHEN_TRUE) && lysc_has_when(schema);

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
                if (!(p->flags & LYD_WHEN_TRUE) && lysc_has_when(p->schema)) {
                    pending = 1;
                }
            }
        }
        if (pending) {
            return LY_EINCOMPLETE;
        }
    }
]=])
# Named child steps find a single instance by hash. Apply the same rules,
# including visibility of the context node. A dummy has no key or value, so
# it cannot match a predicate (inst).
# In JSON, quotes decide which type of a union a value has. A search by hash
# for the text found only the type that accepts the text without them.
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

/* The encoding that a value of the type needs in JSON, 0 if other data decides
 * whether the value is valid. */
static uint32_t
cam_encoding(const struct lysc_type *type)
{
    if (LYSC_GET_TYPE_PLG(type->plugin_ref)->validate_tree) {
        return 0;
    }
    switch (type->basetype) {
    case LY_TYPE_UINT8:
    case LY_TYPE_UINT16:
    case LY_TYPE_UINT32:
    case LY_TYPE_INT8:
    case LY_TYPE_INT16:
    case LY_TYPE_INT32:
        return LYD_VALHINT_DECNUM;
    case LY_TYPE_UINT64:
    case LY_TYPE_INT64:
        return LYD_VALHINT_NUM64;
    case LY_TYPE_BOOL:
        return LYD_VALHINT_BOOLEAN;
    case LY_TYPE_EMPTY:
        return LYD_VALHINT_EMPTY;
    default:
        return LYD_VALHINT_STRING;
    }
}

/* number of encodings */
#define CAM_ENCODINGS 5

/* All the encodings of a union that is the type of one key of a list, 0 if there
 * is only one encoding or more than one such key. */
static uint32_t
cam_encodings(const struct lysc_node *list)
{
    const struct lysc_type *type = NULL;
    const struct lysc_node *key;
    struct lysc_type **types;
    LY_ARRAY_COUNT_TYPE u;
    uint32_t encodings = 0;

    if (list->nodetype != LYS_LIST) {
        return 0;
    }
    for (key = lysc_node_child(list); key && (key->flags & LYS_KEY); key = key->next) {
        if (cam_real_type(key)->basetype != LY_TYPE_UNION) {
            continue;
        } else if (type) {
            return 0;
        }
        type = cam_real_type(key);
    }
    if (type) {
        types = ((const struct lysc_type_union *)type)->types;
        LY_ARRAY_FOR(types, u) {
            encodings |= cam_encoding(types[u]);
        }
    }
    return (encodings & (encodings - 1)) ? encodings : 0;
}

static LY_ERR
cam_create_entry(const struct lysc_node *scnode, const struct ly_path_predicate *predicates, uint32_t hints,
        struct lyd_node **entry)
{
    struct lyd_node *list, *key;
    const struct lysc_node *schema;
    LY_ARRAY_COUNT_TYPE u;
    LY_ERR rc;

    if (scnode->nodetype == LYS_LEAFLIST) {
        return lyd_create_term(scnode, NULL, predicates[0].value, strlen(predicates[0].value) * 8, 1, 1, NULL,
                LY_VALUE_CANON, NULL, hints, NULL, entry);
    }

    LY_CHECK_RET(lyd_create_inner(scnode, &list));
    LY_ARRAY_FOR(predicates, u) {
        schema = predicates[u].key;
        rc = lyd_create_term(schema, NULL, predicates[u].value, strlen(predicates[u].value) * 8, 1, 1, NULL, LY_VALUE_JSON,
                NULL, (cam_real_type(schema)->basetype == LY_TYPE_UNION) ? hints : LYD_HINT_DATA, NULL, &key);
        LY_CHECK_ERR_RET(rc, lyd_free_tree(list), rc);
        lyd_insert_node(list, NULL, key, LYD_INSERT_NODE_DEFAULT);
    }
    lyd_hash(list);
    *entry = list;
    return LY_SUCCESS;
}

/* Create the entries that a search by hash looks for: one for each type that the
 * text in the predicates can have. */
static LY_ERR
cam_create_entries(const struct lysc_node *scnode, const struct ly_path_predicate *predicates, struct lyd_node **entries,
        uint32_t *count)
{
    uint32_t encodings = cam_encodings(scnode), hint, i, *prev_lo, temp_lo = 0;
    struct lyd_node *entry;
    LY_ERR rc;

    LY_CHECK_RET(cam_create_entry(scnode, predicates, LYD_HINT_DATA, &entries[0]));
    *count = 1;

    for (hint = 1; hint <= encodings; hint <<= 1) {
        if (!(encodings & hint)) {
            continue;
        }
        prev_lo = ly_temp_log_options(&temp_lo);
        rc = cam_create_entry(scnode, predicates, hint, &entry);
        ly_temp_log_options(prev_lo);
        LY_CHECK_RET(rc == LY_EMEM, rc);
        for (i = 0; !rc && (i < *count); ++i) {
            if (!lyd_compare_single(entries[i], entry, 0)) {
                lyd_free_tree(entry);
                rc = LY_EEXIST;
            }
        }
        if (!rc) {
            entries[(*count)++] = entry;
        }
    }
    return LY_SUCCESS;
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
        for (j = 0; !j || (j < count); ++j) {
            /* find the node using hashes */
            if (entries[j]) {
                r = lyd_find_sibling_first(siblings, entries[j], &sub);
            } else {
                r = lyd_find_sibling_val(siblings, scnode, NULL, 0, &sub);
            }
            if ((r == LY_ENOTFOUND) && (result.used == found) && (j + 1 >= count)) {
                /* may still be an opaque node */
                r = lyd_find_sibling_opaq_next(siblings, scnode->name, &sub);
            }
            LY_CHECK_ERR_GOTO(r && (r != LY_ENOTFOUND), ret = r, cleanup);

            /* when check */
            if (r || (!(options & LYXP_IGNORE_WHEN) && (entries[j] || (sub != set->when_node)) && cam_when_hides(set, sub))) {
                continue;
            } else if (!(options & LYXP_IGNORE_WHEN) && (sub != set->when_node) && sub->schema &&
                    lysc_has_when(sub->schema) && !(sub->flags & LYD_WHEN_TRUE)) {
                ret = LY_EINCOMPLETE;
                goto cleanup;
            }

            /* pos filled later */
            set_insert_node(&result, sub, 0, LYXP_NODE_ELEM, result.used);
        }
        order |= (result.used > found + 1);
        found = result.used;
    }

    /* move result to the set */
]=])
replace_once([=[
    /* create specific data instance if needed */
    if (scnode->nodetype == LYS_LIST) {
        LY_CHECK_GOTO(ret = lyd_create_list(scnode, predicates, NULL, 1, &inst), cleanup);
    } else if (scnode->nodetype == LYS_LEAFLIST) {
        LY_CHECK_GOTO(ret = lyd_create_term(scnode, NULL, predicates[0].value, strlen(predicates[0].value) * 8, 1, 1,
                NULL, LY_VALUE_CANON, NULL, LYD_HINT_DATA, NULL, &inst), cleanup);
    }
]=] [=[
    /* create specific data instances if needed */
    if (scnode->nodetype & (LYS_LIST | LYS_LEAFLIST)) {
        LY_CHECK_GOTO(ret = cam_create_entries(scnode, predicates, entries, &count), cleanup);
    }
]=])
replace_once([=[
    struct lyxp_set result;
    struct lyd_node *sub, *inst = NULL;

    assert(scnode && (!(scnode->nodetype & (LYS_LIST | LYS_LEAFLIST)) || predicates));
]=] [=[
    struct lyxp_set result;
    struct lyd_node *sub, *entries[CAM_ENCODINGS] = {0};
    uint32_t j, count = 0, found = 0;
    ly_bool order = 0;

    assert(scnode && (!(scnode->nodetype & (LYS_LIST | LYS_LEAFLIST)) || predicates));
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
    for (j = 0; j < count; ++j) {
        lyd_free_tree(entries[j]);
    }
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

# The string of anydata had the whole document in it, and anydata without
# content crashed.
replace_range("            any = (struct lyd_node_any *)node;"
              "                rc = cast_string_realloc(set->ctx, indent * 2 + strlen(line) + 1, str, used, size);" [=[
            rc = lyd_any_value_str(node, LYD_XML, &buf);
            LY_CHECK_ERR_RET(rc, free(buf), rc);

            for (line = buf ? strtok_r(buf, "\n", &ptr) : NULL; line; line = strtok_r(NULL, "\n", &ptr)) {
]=])
replace_once([=[            } while ((line = strtok_r(NULL, "\n", &ptr)));]=] "            }")
replace_once([=[
    struct lyd_node_any *any;
    LY_ERR rc;

    if ((set->root_type == LYXP_NODE_ROOT_CONFIG)]=] [=[
    LY_ERR rc;

    if ((set->root_type == LYXP_NODE_ROOT_CONFIG)]=])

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
/* The canonical form of a text as a value of the type. */
static LY_ERR
cam_canonize(const struct ly_ctx *ctx, const struct lysc_type *type, const struct lysc_node *schema, const char *str,
        LY_VALUE_FORMAT format, void *prefix_data, char **canon)
{
    struct lyplg_type *type_plg = LYSC_GET_TYPE_PLG(type->plugin_ref);
    struct lyd_value value = {0};
    struct ly_err_item *err = NULL;
    const char *text;
    LY_ERR rc;

    rc = type_plg->store(ctx, type, str, strlen(str) * 8, 0, format, prefix_data, LYD_HINT_DATA, schema, &value, NULL,
            &err);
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

    return LY_SUCCESS;
]=])
# Conversion changed the other operand for all the nodes that follow. Only text
# in the expression needs it, the text of another node is compared as it is.
replace_once([=[
    struct lyxp_set tmp1 = {0};
    LY_ERR rc = LY_SUCCESS;

    assert(set1->type == LYXP_SET_NODE_SET);
]=] [=[
    struct lyxp_set tmp1 = {0}, tmp2 = {0};
    LY_ERR rc = LY_SUCCESS;

    assert(set1->type == LYXP_SET_NODE_SET);
]=])
replace_once([=[
    /* canonize set2 */
    LY_CHECK_GOTO(rc = set_comp_canonize(set2, &set1->val.nodes[idx1]), cleanup);
]=] [=[
    if (set2->type == LYXP_SET_NODE_SET) {
        tmp1.format = LY_VALUE_CANON;
        tmp1.prefix_data = NULL;
    }

    /* canonize a copy of set2 */
    if ((set2->type == LYXP_SET_STRING) && (set2->format != LY_VALUE_CANON)) {
        set_fill_set(&tmp2, set2);
        LY_CHECK_ERR_GOTO(!tmp2.val.str, LOGMEM(set1->ctx); rc = LY_EMEM, cleanup);
        LY_CHECK_GOTO(rc = set_comp_canonize(&tmp2, &set1->val.nodes[idx1]), cleanup);
        set2 = &tmp2;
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

    if (arg->type == LYXP_SET_NODE_SET) {
        arg->format = LY_VALUE_CANON;
        arg->prefix_data = NULL;
    }
    rc = lyxp_set_cast(arg, LYXP_SET_STRING);
    LY_CHECK_RET(rc);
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
cam_set_meta(struct lyxp_set *set, const struct lys_module *mod, const char *ncname, uint32_t ncname_len)
{
    struct lyxp_set result;
    struct lyd_meta *sub;
    uint32_t i;

    set_init(&result, set);
    for (i = 0; i < set->used; ++i) {
        if (set->val.nodes[i].type != LYXP_NODE_ELEM) {
            continue;
        }
        LY_LIST_FOR(set->val.nodes[i].node->meta, sub) {
            /* the first instance of a sorted list has metadata that is never printed */
            if (!lyd_meta_is_internal(sub) && (!mod || (sub->annotation->module == mod)) &&
                    (!ncname || !ly_strncmp(sub->name, ncname, ncname_len))) {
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

    return cam_set_meta(set, mod, ncname, ncname_len);
}
]=])
replace_range([=[
    for (uint32_t i = 0; i < set->used; ) {
        ly_bool replaced = 0;
]=]
              [=[
/**
 * @brief Move context @p set1 single item to the result of a comparison.]=] [=[

    return cam_set_meta(set, mod, ncname, ncname_len);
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
]=] [=[
    struct lyxp_set *set_all_desc = NULL;
]=])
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
file(WRITE "${xpath}" "${source}")

# A leafref is resolved by an expression with its value in it, which has the
# names of modules. If the schema uses such a name as the prefix of another
# module, find the targets without the value, then compare the values. A leafref
# followed by "deref" has access to the same nodes as the rest of the expression.
set(plugins "${directory}/plugins_types.c")
file(SHA256 "${plugins}" digest)
if(NOT digest STREQUAL "7e0c6bea996c9e5f1533b4f49496a134828ba1e34f5c5596a895ef01678a3708")
    message(FATAL_ERROR "Review the libyang leafref resolution workaround for this version")
endif()
file(READ "${plugins}" source)
replace_once([=[
LIBYANG_API_DEF LY_ERR
lyplg_type_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg)
{
]=] [=[
/* Whether a leafref refers to a value of the same type. Only one of two unions
 * can have a reference as its member, which the comparison takes for a
 * different value. */
static ly_bool
cam_same_value(const struct ly_ctx *ctx, struct lyplg_type *type_plg, const struct lyd_value *target,
        const struct lyd_value *value)
{
    return !type_plg->compare(ctx, target, value) || ((value->realtype->basetype == LY_TYPE_UNION) &&
           !strcmp(lyd_value_get_canonical(ctx, target), lyd_value_get_canonical(ctx, value)));
}

/* Whether the values of a type have names of modules. */
static ly_bool
cam_names_modules(const struct lysc_type *type)
{
    const struct lysc_type_union *type_u = (const struct lysc_type_union *)type;
    LY_ARRAY_COUNT_TYPE u;
    const char *id;

    switch (type->basetype) {
    case LY_TYPE_LEAFREF:
        return cam_names_modules(((const struct lysc_type_leafref *)type)->realtype);
    case LY_TYPE_UNION:
        LY_ARRAY_FOR(type_u->types, u) {
            if (cam_names_modules(type_u->types[u])) {
                return 1;
            }
        }
        return 0;
    case LY_TYPE_STRING:
        /* types of strings for XPath expressions and instance identifiers */
        id = LYSC_GET_TYPE_PLG(type->plugin_ref)->id;
        return strstr(id, "xpath") || strstr(id, "instance-identifier");
    default:
        return (type->basetype == LY_TYPE_IDENT) || (type->basetype == LY_TYPE_INST);
    }
}

/* Whether a value has the name of a module that is the prefix of another one. */
static ly_bool
cam_foreign_prefix(const struct lysc_type *type, const struct ly_ctx *ctx, const char *str, LY_VALUE_FORMAT format,
        void *prefix_data)
{
    const struct lys_module *mod;
    const char *start, *end;

    if (!cam_names_modules(type)) {
        return 0;
    }
    for (end = strchr(str, ':'); end; end = strchr(end + 1, ':')) {
        for (start = end; (start > str) && (isalnum((unsigned char)start[-1]) || strchr("_-.", start[-1])); --start) {}
        mod = (start < end) ? ly_resolve_prefix(ctx, start, end - start, format, prefix_data) : NULL;
        if (mod && ly_strncmp(mod->name, start, end - start)) {
            return 1;
        }
    }
    return 0;
}

LIBYANG_API_DEF LY_ERR
lyplg_type_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg)
{
    return cam_resolve_leafref(lref, node, value, tree, targets, errmsg, NULL, LYXP_IGNORE_WHEN);
}

LY_ERR
cam_resolve_leafref(const struct lysc_type_leafref *lref, const struct lyd_node *node, struct lyd_value *value,
        const struct lyd_node *tree, struct ly_set **targets, char **errmsg, const struct lyxp_set *caller,
        uint32_t options)
{
]=])
replace_once([=[
    if (!strchr(val_str, '\"') || !strchr(val_str, '\'')) {
]=] [=[
    if ((!strchr(val_str, '\"') || !strchr(val_str, '\'')) &&
            !cam_foreign_prefix(lref->realtype, LYD_CTX(node), val_str, LY_VALUE_SCHEMA_RESOLVED, lref->prefixes)) {
]=])
replace_once([=[
    rc = lyxp_eval(LYD_CTX(node), target_path ? target_path : lref->path, node->schema->module,
            LY_VALUE_SCHEMA_RESOLVED, lref->prefixes, node, node, tree, NULL, &set, LYXP_IGNORE_WHEN);
]=] [=[
    rc = cam_xpath_eval(LYD_CTX(node), target_path ? target_path : lref->path, node->schema->module,
            LY_VALUE_SCHEMA_RESOLVED, lref->prefixes, node, node, tree, NULL, &set, options, NULL, caller);
]=])
foreach(found IN ITEMS "break;" "rc = ly_set_add(")
    replace_once("            if (!type_plg->compare(LYD_CTX(node), &((struct lyd_node_term *)set.val.nodes[i].node)->value, value)) {
                ${found}"
                 "            if (cam_same_value(LYD_CTX(node), type_plg, &((struct lyd_node_term *)set.val.nodes[i].node)->value, value)) {
                ${found}")
endforeach()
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
file(WRITE "${leafref}" "${source}")

# A union reports every failed leafref as a missing target.
set(union "${directory}/plugins_types/union.c")
file(SHA256 "${union}" digest)
if(NOT digest STREQUAL "f425777693f79db5fcfdc588150f5f209a8b32a480238e46cff36ae1605b9535")
    message(FATAL_ERROR "Review the libyang union annotation workaround for this version")
endif()
file(READ "${union}" source)
replace_once("    if (!err || (type->basetype != LY_TYPE_LEAFREF)) {"
             "    if (!err || (type->basetype != LY_TYPE_LEAFREF) || !((const struct lysc_type_leafref *)type)->realtype) {")
replace_once([=[
/**
 * @brief Find the first valid type for a union value.
]=] [=[
/* The number of the member in the LYB form of a value. */
uint32_t
cam_union_index(const struct lyd_value_union *value)
{
    uint32_t index = 0;

    lyb_parse_union(value->original, 0, &index, NULL, NULL);
    return index;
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

/**
 * @brief Find the first valid type for a union value.
]=])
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
file(WRITE "${parser}" "${source}")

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
