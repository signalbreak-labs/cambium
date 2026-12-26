// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

//go:build cgo

package libyangbackend

import "github.com/signalbreak-labs/cambium/go/internal/libyang"

// ErrSchemaShapeLimit is returned when the node limit is nonpositive or too
// small for the complete selected subtree. Check it with errors.Is.
var ErrSchemaShapeLimit = libyang.ErrSchemaShapeLimit

// SchemaField is one compiled data definition in a SchemaShape snapshot.
// Depth is relative to the selected root (zero). Module, Namespace and
// Revision identify the defining module, including across an augment.
// Revision and Description are empty when absent. BaseType is the outer
// built-in type of a leaf or leaf-list, and BaseTypeUnknown otherwise.
// Mandatory is the compiled flag, which can propagate from children.
// OrderedBy reflects the compiled collection flags. This includes user
// ordering on keyless lists and state leaf-lists without an explicit clause.
// MaxElements is zero for unbounded lists and non-list nodes.
type SchemaField struct {
	Name, Module, Namespace, Revision, Description string
	Depth                                          int
	Kind                                           SchemaNodeKind
	BaseType                                       BaseType
	Config                                         Config
	Status                                         Status
	OrderedBy                                      OrderedBy
	IsKey, Mandatory, Presence                     bool
	MinElements, MaxElements                       uint32
}

// SchemaShape copies the data definitions at an absolute schema path in
// depth-first compiled schema order, with list keys first in key-statement
// order. Include choice and case steps. Qualify the first step and each
// module change with the module name. Predicates, RPCs, actions and
// notifications are outside this view.
//
// The returned slice belongs to the caller and survives loads and Close.
// maxNodes limits the number of fields including the root. Errors never
// return partial results. For type restrictions, resolved references,
// identities and other semantic metadata, use Schema.
func (c *Context) SchemaShape(path string, maxNodes int) ([]SchemaField, error) {
	if c == nil {
		return nil, wrap("schema tree", ErrContextClosed)
	}
	raw, err := c.raw.SchemaShape(path, maxNodes)
	if err != nil {
		return nil, wrap("schema tree", err)
	}
	fields := make([]SchemaField, len(raw))
	for i, r := range raw {
		fields[i] = SchemaField{
			Name: r.Name, Module: r.Module, Namespace: r.Namespace, Revision: r.Revision, Description: r.Description,
			Depth: r.Depth, Kind: kindFromRaw(r.Kind), BaseType: baseTypeFromRaw(r.BaseType),
			Config: configFromRaw(r.Config), Status: statusFromRaw(r.Status),
			IsKey: r.IsKey, Mandatory: r.Mandatory, Presence: r.Presence,
			MinElements: r.MinElements, MaxElements: r.MaxElements,
		}
		if r.OrderedByUser {
			fields[i].OrderedBy = OrderedByUser
		}
	}
	return fields, nil
}
