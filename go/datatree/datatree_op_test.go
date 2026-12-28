// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const opTestSchema = `module ops {
  yang-version 1.1;
  namespace "urn:ops";
  prefix ops;

  leaf top-mandatory {
    type string;
    mandatory true;
  }
  leaf top-default {
    type string;
    default "ds-default";
  }

  rpc reset {
    input {
      must "count(mode) = 1";
      leaf z { type string; default "z-def"; }
      leaf mode {
        type enumeration {
          enum soft;
          enum hard;
        }
        mandatory true;
      }
      leaf a { type string; }
    }
    output {
      leaf status { type string; mandatory true; }
      leaf detail { type string; default "ok"; }
    }
  }

  rpc ping {}

  container device {
    must "false()";
    leaf id { type string; }
    leaf trailing { type string; }
    action restart {
      input {
        leaf delay { type uint32; default 5; }
        leaf reason { type string; }
      }
      output {
        leaf ack { type boolean; }
      }
    }
    notification alarm {
      leaf severity { type string; mandatory true; }
      leaf code { type uint32; default 100; }
    }
  }

  list service {
    key "name";
    leaf name { type string; }
    action reload {
      input {
        leaf target {
          type string;
          must ". = ../../name";
        }
      }
      output {
        leaf ok { type boolean; }
      }
    }
    notification event {
      leaf message { type string; }
    }
  }

  notification sys-event {
    leaf msg { type string; }
    leaf level { type string; default "info"; }
  }
}`

func loadOpMod(t *testing.T) cambium.Module {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LoadModuleStr(opTestSchema); err != nil {
		t.Fatalf("LoadModuleStr: %v", err)
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(ctx.Close)
	mod, err := ctx.Schema("ops")
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	return mod
}

func TestOpRPCRoundTripAndOrder(t *testing.T) {
	mod := loadOpMod(t)

	// Scrambled input; output must preserve schema order (z, mode, a) — invariant I4.
	inXML := `<reset xmlns="urn:ops"><a>a1</a><mode>soft</mode><z>z1</z></reset>`
	tree, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(inXML))
	if err != nil {
		t.Fatalf("ParseOp RPC XML: %v", err)
	}
	if tree.OpType() != datatree.OpTypeRPC {
		t.Fatalf("OpType = %v, want OpTypeRPC", tree.OpType())
	}
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate RPC: %v", err)
	}
	gotXML, err := tree.Serialize(datatree.FormatXML)
	if err != nil {
		t.Fatalf("Serialize XML: %v", err)
	}
	wantXML := `<reset xmlns="urn:ops"><z>z1</z><mode>soft</mode><a>a1</a></reset>`
	if string(gotXML) != wantXML {
		t.Fatalf("XML mismatch:\n got: %s\nwant: %s", gotXML, wantXML)
	}
	gotJSON, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize JSON_IETF: %v", err)
	}
	wantJSON := `{"ops:reset":{"z":"z1","mode":"soft","a":"a1"}}`
	if string(gotJSON) != wantJSON {
		t.Fatalf("JSON mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
	}

	// Cross-format JSON -> XML round-trip.
	tree2, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(`{"ops:reset":{"a":"a1","mode":"hard"}}`))
	if err != nil {
		t.Fatalf("ParseOp RPC JSON: %v", err)
	}
	if err := tree2.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults: %v", err)
	}
	if err := tree2.Validate(); err != nil {
		t.Fatalf("Validate after ApplyDefaults: %v", err)
	}
	gotXML2, err := tree2.Serialize(datatree.FormatXML)
	if err != nil {
		t.Fatalf("Serialize XML2: %v", err)
	}
	wantXML2 := `<reset xmlns="urn:ops"><z>z-def</z><mode>hard</mode><a>a1</a></reset>`
	if string(gotXML2) != wantXML2 {
		t.Fatalf("ApplyDefaults XML mismatch:\n got: %s\nwant: %s", gotXML2, wantXML2)
	}
	if _, ok := tree2.Find("/top-default"); ok {
		t.Fatal("ApplyDefaults must not materialize unrelated top-level datastore defaults")
	}

	// Navigation accessors.
	roots := tree.RootNodes()
	if len(roots) != 1 || !roots[0].IsRPC() || roots[0].IsAction() || roots[0].IsNotification() {
		t.Fatalf("unexpected RPC root node flags: %+v", roots)
	}
	if len(roots[0].Children()) != 3 {
		t.Fatalf("got %d RPC children, want 3", len(roots[0].Children()))
	}
	modeNode, ok := tree.Find("/reset/mode")
	if !ok || modeNode.Name() != "mode" {
		t.Fatalf("Find(/reset/mode) = (%+v, %v)", modeNode, ok)
	}

	// Reply side.
	reply, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeReply, []byte(`<reset xmlns="urn:ops"><status>done</status></reset>`))
	if err != nil {
		t.Fatalf("ParseOp Reply: %v", err)
	}
	if err := reply.Validate(); err != nil {
		t.Fatalf("Validate Reply: %v", err)
	}
	if err := reply.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults Reply: %v", err)
	}
	gotReplyJSON, err := reply.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize Reply JSON: %v", err)
	}
	if string(gotReplyJSON) != `{"ops:reset":{"status":"done","detail":"ok"}}` {
		t.Fatalf("Reply JSON = %s", gotReplyJSON)
	}

	// Empty payload.
	empty, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(`<ping xmlns="urn:ops"/>`))
	if err != nil {
		t.Fatalf("ParseOp empty ping XML: %v", err)
	}
	if err := empty.Validate(); err != nil {
		t.Fatalf("Validate empty ping: %v", err)
	}
	emptyJSON, err := empty.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize empty ping JSON: %v", err)
	}
	if string(emptyJSON) != `{"ops:ping":{}}` {
		t.Fatalf("empty ping JSON = %s", emptyJSON)
	}
}

func TestOpStrictSideSeparationAndErrors(t *testing.T) {
	mod := loadOpMod(t)

	for name, fn := range map[string]func() error{
		"output leaf in rpc input": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(`<reset xmlns="urn:ops"><status>bad</status></reset>`))
			return err
		},
		"input leaf in rpc reply": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeReply, []byte(`<reset xmlns="urn:ops"><mode>soft</mode></reset>`))
			return err
		},
		"rpc rejected in Parse": func() error {
			_, err := datatree.Parse(mod, datatree.FormatXML, []byte(`<reset xmlns="urn:ops"><mode>soft</mode></reset>`))
			return err
		},
		"OpTypeData rejected in ParseOp": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeData, []byte(`<reset xmlns="urn:ops"/>`))
			return err
		},
		"empty operation document": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(`{}`))
			return err
		},
		"two operations in one document": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(`<reset xmlns="urn:ops"><mode>soft</mode></reset><ping xmlns="urn:ops"/>`))
			return err
		},
		"extra unrelated top-level sibling": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(`{"ops:top-default":"x","ops:ping":{}}`))
			return err
		},
		"top-level rpc wrapped in action envelope": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(`<action xmlns="urn:ietf:params:xml:ns:yang:1"><reset xmlns="urn:ops"><mode>soft</mode></reset></action>`))
			return err
		},
		"multiple list ancestor entries with action": func() error {
			_, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(`{"ops:service":[{"name":"s1","reload":{"target":"s1"}},{"name":"s2","reload":{"target":"s2"}}]}`))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := fn(); err == nil {
				t.Fatalf("%s: expected error, got nil", name)
			}
		})
	}
}

func TestOpActionsAndNotifications(t *testing.T) {
	mod := loadOpMod(t)

	// Action wrapped in RFC 7950 <action> envelope with interleaved data siblings.
	actXML := `<action xmlns="urn:ietf:params:xml:ns:yang:1"><device xmlns="urn:ops"><trailing>t</trailing><restart><reason>maint</reason></restart><id>d1</id></device></action>`
	tree, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(actXML))
	if err != nil {
		t.Fatalf("ParseOp action: %v", err)
	}
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults action: %v", err)
	}
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate action (must ignore ancestor datastore must/mandatory): %v", err)
	}
	gotXML, err := tree.Serialize(datatree.FormatXML)
	if err != nil {
		t.Fatalf("Serialize action XML: %v", err)
	}
	// Enclosing data siblings (id, trailing) come first, then action (restart).
	wantXML := `<device xmlns="urn:ops"><id>d1</id><trailing>t</trailing><restart><delay>5</delay><reason>maint</reason></restart></device>`
	if string(gotXML) != wantXML {
		t.Fatalf("action XML mismatch:\n got: %s\nwant: %s", gotXML, wantXML)
	}
	actNode, ok := tree.Find("/device/restart")
	if !ok || !actNode.IsAction() || actNode.IsRPC() || actNode.IsNotification() {
		t.Fatalf("Find(/device/restart) = (%+v, %v)", actNode, ok)
	}

	// Action inside keyed list with XPath referencing enclosing list key.
	listActXML := `<action xmlns="urn:ietf:params:xml:ns:yang:1"><service xmlns="urn:ops"><name>api</name><reload><target>api</target></reload></service></action>`
	listTree, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(listActXML))
	if err != nil {
		t.Fatalf("ParseOp list action: %v", err)
	}
	if err := listTree.Validate(); err != nil {
		t.Fatalf("Validate list action: %v", err)
	}
	badListActXML := `<action xmlns="urn:ietf:params:xml:ns:yang:1"><service xmlns="urn:ops"><name>api</name><reload><target>wrong</target></reload></service></action>`
	badListTree, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(badListActXML))
	if err != nil {
		t.Fatalf("ParseOp bad list action: %v", err)
	}
	if err := badListTree.Validate(); err == nil || !strings.Contains(err.Error(), "must") {
		t.Fatalf("expected must violation on bad list action target, got %v", err)
	}
	// Missing list key on ancestor list entry.
	noKeyXML := `<action xmlns="urn:ietf:params:xml:ns:yang:1"><service xmlns="urn:ops"><reload><target>api</target></reload></service></action>`
	noKeyTree, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeRPC, []byte(noKeyXML))
	if err != nil {
		t.Fatalf("ParseOp keyless action: %v", err)
	}
	if err := noKeyTree.Validate(); err == nil || !strings.Contains(err.Error(), "missing key") {
		t.Fatalf("expected missing key violation, got %v", err)
	}

	// Action reply.
	actReply, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeReply, []byte(`{"ops:device":{"restart":{"ack":true}}}`))
	if err != nil {
		t.Fatalf("ParseOp action reply: %v", err)
	}
	if err := actReply.Validate(); err != nil {
		t.Fatalf("Validate action reply: %v", err)
	}

	// Top-level notification.
	notif, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeNotification, []byte(`<sys-event xmlns="urn:ops"><msg>hi</msg></sys-event>`))
	if err != nil {
		t.Fatalf("ParseOp notification: %v", err)
	}
	if err := notif.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults notification: %v", err)
	}
	if err := notif.Validate(); err != nil {
		t.Fatalf("Validate notification: %v", err)
	}
	if roots := notif.RootNodes(); len(roots) != 1 || !roots[0].IsNotification() || roots[0].IsRPC() || roots[0].IsAction() {
		t.Fatalf("unexpected notification root node flags: %+v", roots)
	}
	gotNotifJSON, err := notif.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize notification JSON: %v", err)
	}
	if string(gotNotifJSON) != `{"ops:sys-event":{"msg":"hi","level":"info"}}` {
		t.Fatalf("notification JSON = %s", gotNotifJSON)
	}

	// Nested notification under keyed list.
	nestedNotif, err := datatree.ParseOp(mod, datatree.FormatXML, datatree.OpTypeNotification, []byte(`<service xmlns="urn:ops"><name>web</name><event><message>up</message></event></service>`))
	if err != nil {
		t.Fatalf("ParseOp nested notification: %v", err)
	}
	if err := nestedNotif.Validate(); err != nil {
		t.Fatalf("Validate nested notification: %v", err)
	}
}
