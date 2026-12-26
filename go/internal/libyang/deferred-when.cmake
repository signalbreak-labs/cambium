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
                    ctx_node, ctx_node, tree, NULL, &xp_set, LYXP_SCHEMA | xpath_opts, when);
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
    enum lyxp_node_type root_type;          /**< Type of root node. */")
set(eval_args [=[const struct ly_ctx *ctx, const struct lyxp_expr *exp, const struct lys_module *cur_mod,
        LY_VALUE_FORMAT format, void *prefix_data, const struct lyd_node *cur_node, const struct lyd_node *ctx_node,
        const struct lyd_node *tree, const struct lyxp_var *vars, struct lyxp_set *set, uint32_t options]=])
replace_once("LY_ERR lyxp_eval(${eval_args});" "LY_ERR lyxp_eval(${eval_args});

LY_ERR cam_xpath_eval(${eval_args},
        const struct lysc_when *when);")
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
    new->when = set->when;")
replace_once("LY_ERR
lyxp_eval(${eval_args})
{" "LY_ERR
lyxp_eval(${eval_args})
{
    return cam_xpath_eval(ctx, exp, cur_mod, format, prefix_data, cur_node, ctx_node, tree, vars, set, options, NULL);
}

LY_ERR
cam_xpath_eval(${eval_args},
        const struct lysc_when *when)
{")
replace_once("    set->cur_node = cur_node;"
             "    set->cur_node = cur_node;
    set->when = when;")
replace_once([=[
    LY_CHECK_GOTO(rc = lyxp_eval(set->ctx, val_exp, set->cur_mod, set->format, set->prefix_data, set->cur_node,
            ctx_node, set->tree, NULL, &set2, 0), cleanup);
]=] [=[
    LY_CHECK_GOTO(rc = cam_xpath_eval(set->ctx, val_exp, set->cur_mod, set->format, set->prefix_data, set->cur_node,
            ctx_node, set->tree, NULL, &set2, 0, set->when), cleanup);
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
    schema = lyd_node_schema(set->cur_node);
    return schema && (node != set->cur_node) && cam_when_governs(set->when, schema) && cam_contains(set->cur_node, node);
}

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
# These functions read the stored value without casting it to a string. An
# opaque node has no schema to say what that value is.
replace_once("    if (args[0]->used && (args[0]->val.nodes[0].node->schema->nodetype & LYD_NODE_TERM)) {"
             "    if (args[0]->used && args[0]->val.nodes[0].node->schema && !cam_when_hides(set, args[0]->val.nodes[0].node) &&
            (args[0]->val.nodes[0].node->schema->nodetype & LYD_NODE_TERM)) {")
replace_once([=[
    lyxp_set_free_content(set);
    if (args[0]->used) {
        leaf = (struct lyd_node_term *)args[0]->val.nodes[0].node;
        sleaf = (struct lysc_node_leaf *)leaf->schema;
        ret = xpath_deref_type(]=] [=[
    lyxp_set_free_content(set);
    if (args[0]->used && args[0]->val.nodes[0].node->schema && !cam_when_hides(set, args[0]->val.nodes[0].node)) {
        leaf = (struct lyd_node_term *)args[0]->val.nodes[0].node;
        sleaf = (struct lysc_node_leaf *)leaf->schema;
        ret = xpath_deref_type(]=])
replace_once("            if (!sleaf || !(sleaf->nodetype & LYD_NODE_TERM)) {"
             "            if (!sleaf || !(sleaf->nodetype & LYD_NODE_TERM) || cam_when_hides(set, &leaf->node)) {")
replace_once("        if ((sleaf->nodetype & (LYS_LEAF | LYS_LEAFLIST)) && (sleaf->type->basetype == LY_TYPE_ENUM)) {"
             "        if (sleaf && !cam_when_hides(set, &leaf->node) && (sleaf->nodetype & (LYS_LEAF | LYS_LEAFLIST)) &&
                (sleaf->type->basetype == LY_TYPE_ENUM)) {")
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
    if (!(options & LYXP_IGNORE_WHEN) && (node != set->cur_node)) {
        ly_bool pending = !(node->flags & LYD_WHEN_TRUE) && lysc_has_when(schema);

        if (cam_when_hides(set, node)) {
            return LY_ENOT;
        }
        if ((axis == LYXP_AXIS_DESCENDANT) || (axis == LYXP_AXIS_DESCENDANT_OR_SELF) ||
                (axis == LYXP_AXIS_FOLLOWING) || (axis == LYXP_AXIS_PRECEDING)) {
            for (const struct lyd_node *p = node->parent; p && !cam_contains(p, set->cur_node); p = p->parent) {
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
replace_once([=[
        if (!(options & LYXP_IGNORE_WHEN) && sub && lysc_has_when(sub->schema) && !(sub->flags & LYD_WHEN_TRUE)) {
            ret = LY_EINCOMPLETE;
            goto cleanup;
        }
]=] [=[
        if (!(options & LYXP_IGNORE_WHEN) && sub && (inst || (sub != set->cur_node))) {
            if (cam_when_hides(set, sub)) {
                continue;
            }
            if ((sub != set->cur_node) && sub->schema && lysc_has_when(sub->schema) && !(sub->flags & LYD_WHEN_TRUE)) {
                ret = LY_EINCOMPLETE;
                goto cleanup;
            }
        }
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
file(WRITE "${xpath}" "${source}")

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
