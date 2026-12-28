// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

const withDefaultsExplicitAnnotYANG = `module ietf-netconf-with-defaults {
  yang-version 1.1;
  namespace "urn:ietf:params:xml:ns:yang:ietf-netconf-with-defaults";
  prefix ncwd;
  import ietf-yang-metadata { prefix md; }
  revision 2011-06-01;
  md:annotation default { type boolean; }
}`

const withDefaultsRFC6243YANG = `module ietf-netconf-with-defaults {
  namespace "urn:ietf:params:xml:ns:yang:ietf-netconf-with-defaults";
  prefix ncwd;
  revision 2011-06-01;
}`

func loadWDModules(t *testing.T, sources []string) *cambium.Context {
	t.Helper()
	b, err := cambium.NewContextBuilder(cambium.ContextFlags{})
	if err != nil {
		t.Fatalf("NewContextBuilder: %v", err)
	}
	for i, src := range sources {
		if err := b.LoadModuleStr(src); err != nil {
			t.Fatalf("LoadModuleStr(%d): %v", i, err)
		}
	}
	ctx, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Cleanup(ctx.Close)
	return ctx
}

func TestWithDefaultsConformanceModes(t *testing.T) {
	const modSrc = `module json-ietf-with-defaults-modes {
  namespace "urn:json-ietf-with-defaults-modes";
  prefix jidwm;
  revision 2026-06-15;

  container settings {
    leaf timeout { type uint32; default 30; }
    leaf retries { type uint8; default 3; }
    leaf name { type string; }
  }
}`
	ctx := loadWDModules(t, []string{modSrc})
	mod, err := ctx.Schema("json-ietf-with-defaults-modes")
	if err != nil {
		t.Fatal(err)
	}
	inXML := `<settings xmlns="urn:json-ietf-with-defaults-modes"><timeout>30</timeout><retries>3</retries><name>primary</name></settings>`

	tree, err := datatree.Parse(mod, datatree.FormatXML, []byte(inXML))
	if err != nil {
		t.Fatal(err)
	}
	beforeJSON, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		mode     datatree.WithDefaultsMode
		wantJSON string
		wantXML  string
	}{
		{
			name:     "explicit",
			mode:     datatree.WithDefaultsExplicit,
			wantJSON: `{"json-ietf-with-defaults-modes:settings":{"timeout":30,"retries":3,"name":"primary"}}`,
			wantXML:  `<settings xmlns="urn:json-ietf-with-defaults-modes"><timeout>30</timeout><retries>3</retries><name>primary</name></settings>`,
		},
		{
			name:     "trim",
			mode:     datatree.WithDefaultsTrim,
			wantJSON: `{"json-ietf-with-defaults-modes:settings":{"name":"primary"}}`,
			wantXML:  `<settings xmlns="urn:json-ietf-with-defaults-modes"><name>primary</name></settings>`,
		},
		{
			name:     "report-all",
			mode:     datatree.WithDefaultsReportAll,
			wantJSON: `{"json-ietf-with-defaults-modes:settings":{"timeout":30,"retries":3,"name":"primary"}}`,
			wantXML:  `<settings xmlns="urn:json-ietf-with-defaults-modes"><timeout>30</timeout><retries>3</retries><name>primary</name></settings>`,
		},
		{
			name:     "report-all-tagged without ietf-netconf-with-defaults",
			mode:     datatree.WithDefaultsReportAllTagged,
			wantJSON: `{"json-ietf-with-defaults-modes:settings":{"timeout":30,"retries":3,"name":"primary"}}`,
			wantXML:  `<settings xmlns="urn:json-ietf-with-defaults-modes"><timeout>30</timeout><retries>3</retries><name>primary</name></settings>`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotJSON, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: tc.mode})
			if err != nil {
				t.Fatalf("JSON: %v", err)
			}
			if string(gotJSON) != tc.wantJSON {
				t.Errorf("JSON:\n got: %s\nwant: %s", gotJSON, tc.wantJSON)
			}
			gotXML, err := tree.SerializeWithOptions(datatree.FormatXML, datatree.SerializeOptions{WithDefaults: tc.mode})
			if err != nil {
				t.Fatalf("XML: %v", err)
			}
			if string(gotXML) != tc.wantXML {
				t.Errorf("XML:\n got: %s\nwant: %s", gotXML, tc.wantXML)
			}
		})
	}

	// Non-mutating check.
	afterJSON, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterJSON) != string(beforeJSON) {
		t.Fatalf("SerializeWithOptions mutated tree: before=%s after=%s", beforeJSON, afterJSON)
	}

	// Also verify ReportAll/ReportAllTagged materialize omitted defaults without mutating tree.
	omittedTree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"json-ietf-with-defaults-modes:settings":{"name":"primary"}}`))
	if err != nil {
		t.Fatal(err)
	}
	gotAll, err := omittedTree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsReportAll})
	if err != nil {
		t.Fatal(err)
	}
	wantAll := `{"json-ietf-with-defaults-modes:settings":{"timeout":30,"retries":3,"name":"primary"}}`
	if string(gotAll) != wantAll {
		t.Errorf("report-all omitted:\n got: %s\nwant: %s", gotAll, wantAll)
	}
	stillOmitted, err := omittedTree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	if string(stillOmitted) != `{"json-ietf-with-defaults-modes:settings":{"name":"primary"}}` {
		t.Errorf("report-all mutated tree: %s", stillOmitted)
	}
}

func TestWithDefaultsExplicitAfterApplyDefaults(t *testing.T) {
	const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  container c {
    leaf explicit-def { type uint8; default 5; }
    leaf implicit-cfg { type uint8; default 9; }
    leaf implicit-state { config false; type string; default "ok"; }
  }
}`
	ctx := loadWDModules(t, []string{modSrc})
	mod, err := ctx.Schema("m")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"m:c":{"explicit-def":5}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	gotExplicit, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsExplicit})
	if err != nil {
		t.Fatal(err)
	}
	wantExplicit := `{"m:c":{"explicit-def":5,"implicit-state":"ok"}}`
	if string(gotExplicit) != wantExplicit {
		t.Errorf("explicit after ApplyDefaults:\n got: %s\nwant: %s", gotExplicit, wantExplicit)
	}
	// ApplyDefaults result itself stays intact.
	gotRaw, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatal(err)
	}
	wantAll := `{"m:c":{"explicit-def":5,"implicit-cfg":9,"implicit-state":"ok"}}`
	if string(gotRaw) != wantAll {
		t.Errorf("tree mutated by explicit serialize:\n got: %s\nwant: %s", gotRaw, wantAll)
	}
}

func TestWithDefaultsTrimEdgeCases(t *testing.T) {
	t.Run("canonical values, leaf-lists with annotations, containers, lists, and operations", func(t *testing.T) {
		const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  import ietf-yang-metadata { prefix md; }
  md:annotation note { type string; }
  identity base;
  identity red { base base; }
  typedef flags { type bits { bit active; bit up; } }

  container c {
    leaf num { type uint8; default 30; }
    leaf dec { type decimal64 { fraction-digits 2; } default "1.5"; }
    leaf bs { type flags; default "active up"; }
    leaf id { type identityref { base base; } default red; }
    leaf keep { type string; default "def"; }
    leaf-list ll-all { type uint8; default 1; default 2; }
    leaf-list ll-user { type uint8; ordered-by user; default 1; }
    container empty-np {
      leaf x { type uint8; default 1; }
    }
    container outer-np {
      container annot-np {
        leaf x { type uint8; default 1; }
      }
    }
    container pres {
      presence "keep me";
      leaf x { type uint8; default 1; }
    }
    list row {
      key k;
      leaf k { type uint8; }
      leaf v { type string; default "dv"; }
    }
  }
  rpc ping {
    input {
      leaf count { type uint8; default 1; }
    }
  }
}`
		ctx := loadWDModules(t, []string{ietfYangMetadataYANG, modSrc})
		mod, err := ctx.Schema("m")
		if err != nil {
			t.Fatal(err)
		}
		inXML := `<c xmlns="urn:m" xmlns:m="urn:m">` +
			`<num>+030</num>` +
			`<dec>1.50</dec>` +
			`<bs>up active</bs>` +
			`<id>m:red</id>` +
			`<keep>custom</keep>` +
			`<ll-all>1</ll-all><ll-all>2</ll-all>` +
			`<ll-user>1</ll-user><ll-user m:note="two">2</ll-user><ll-user>1</ll-user><ll-user m:note="three">3</ll-user>` +
			`<empty-np><x>1</x></empty-np>` +
			`<outer-np><annot-np m:note="kept"><x>1</x></annot-np></outer-np>` +
			`<pres><x>1</x></pres>` +
			`<row><k>1</k><v>dv</v></row>` +
			`</c>`
		tree, err := datatree.Parse(mod, datatree.FormatXML, []byte(inXML))
		if err != nil {
			t.Fatal(err)
		}
		got, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsTrim})
		if err != nil {
			t.Fatal(err)
		}
		want := `{"m:c":{"keep":"custom","ll-user":[2,3],"@ll-user":[{"m:note":"two"},{"m:note":"three"}],"outer-np":{"annot-np":{"@":{"m:note":"kept"}}},"pres":{},"row":[{"k":1}]}}`
		if string(got) != want {
			t.Errorf("trim JSON:\n got: %s\nwant: %s", got, want)
		}

		// Operation tree keeps root even when all payload leaves are trimmed.
		opTree, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(`{"m:ping":{"count":1}}`))
		if err != nil {
			t.Fatal(err)
		}
		opTrim, err := opTree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsTrim})
		if err != nil {
			t.Fatal(err)
		}
		if string(opTrim) != `{"m:ping":{}}` {
			t.Errorf("op trim = %s, want {\"m:ping\":{}}", opTrim)
		}
	})

	t.Run("trim keeps leaf-list annotations aligned when trimming first, middle, or last", func(t *testing.T) {
		const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  import ietf-yang-metadata { prefix md; }
  md:annotation note { type string; }
  container p {
    presence "given";
    leaf-list u { type uint8; ordered-by user; default 1; }
  }
}`
		ctx := loadWDModules(t, []string{ietfYangMetadataYANG, modSrc})
		mod, err := ctx.Schema("m")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ name, doc, want string }{
			{"first", `{"m:p":{"u":[1,2],"@u":[null,{"m:note":"two"}]}}`, `{"m:p":{"u":[2],"@u":[{"m:note":"two"}]}}`},
			{"middle", `{"m:p":{"u":[2,1,3,4],"@u":[{"m:note":"two"},null,{"m:note":"three"}]}}`, `{"m:p":{"u":[2,3,4],"@u":[{"m:note":"two"},{"m:note":"three"},null]}}`},
			{"last", `{"m:p":{"u":[2,1],"@u":[{"m:note":"two"}]}}`, `{"m:p":{"u":[2],"@u":[{"m:note":"two"}]}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(tc.doc))
				if err != nil {
					t.Fatal(err)
				}
				got, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsTrim})
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.want {
					t.Errorf("got %s, want %s", got, tc.want)
				}
			})
		}
	})

	t.Run("trim distinguishes union member types and settles optional leafref defaults", func(t *testing.T) {
		const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  identity base;
  identity red { base base; }
  typedef name { type union { type identityref { base base; } type string; } }
  leaf absent { type string; }
  container p {
    presence "given";
    leaf num-or-str { type union { type uint8; type string; } default 1; }
    leaf id-or-str { type name; default m:red; }
    leaf target { type union { type leafref { path "/m:absent"; } type uint8; } }
    leaf req-ref { type union { type leafref { path "../target"; } type boolean; } default "1"; }
    leaf opt-ref { type union { type leafref { path "../target"; require-instance false; } type boolean; } default "1"; }
  }
}`
		ctx := loadWDModules(t, []string{modSrc})
		mod, err := ctx.Schema("m")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ name, doc, want string }{
			{"union uint8 default matches 1", `{"m:p":{"num-or-str":1}}`, `{"m:p":{}}`},
			{"union uint8 default keeps string 1", `{"m:p":{"num-or-str":"1"}}`, `{"m:p":{"num-or-str":"1"}}`},
			{"union identity default matches red", `{"m:p":{"id-or-str":"red"}}`, `{"m:p":{}}`},
			{"union req-ref settles to target uint8 1", `{"m:p":{"target":1,"req-ref":1}}`, `{"m:p":{"target":1}}`},
			{"union req-ref keeps string 1", `{"m:p":{"target":1,"req-ref":"1"}}`, `{"m:p":{"target":1,"req-ref":"1"}}`},
			{"union opt-ref matches first member string 1", `{"m:p":{"target":1,"opt-ref":"1"}}`, `{"m:p":{"target":1}}`},
			{"union opt-ref keeps uint8 1", `{"m:p":{"target":1,"opt-ref":1}}`, `{"m:p":{"target":1,"opt-ref":1}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(tc.doc))
				if err != nil {
					t.Fatal(err)
				}
				got, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsTrim})
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.want {
					t.Errorf("got %s, want %s", got, tc.want)
				}
			})
		}

		// XML string "m:red" bound to another namespace is NOT the identity default.
		xmlStr, err := datatree.Parse(mod, datatree.FormatXML, []byte(`<p xmlns="urn:m" xmlns:m="urn:other"><id-or-str>m:red</id-or-str></p>`))
		if err != nil {
			t.Fatal(err)
		}
		gotXMLStr, err := xmlStr.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsTrim})
		if err != nil {
			t.Fatal(err)
		}
		if string(gotXMLStr) != `{"m:p":{"id-or-str":"m:red"}}` {
			t.Errorf("got %s, want string preserved", gotXMLStr)
		}
	})
}

func TestWithDefaultsReportAllChoiceWhenAndOp(t *testing.T) {
	const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  container c {
    leaf gate { type boolean; default false; }
    leaf gated { when "../gate = 'true'"; type string; default "yes"; }
    choice mode {
      default a;
      case a { leaf la { type string; default "da"; } }
      case b { leaf lb { type string; default "db"; } }
    }
  }
  rpc run {
    input {
      leaf tries { type uint8; default 3; }
    }
  }
}`
	ctx := loadWDModules(t, []string{modSrc})
	mod, err := ctx.Schema("m")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"m:c":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsReportAll})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"m:c":{"gate":false,"la":"da"}}`
	if string(got) != want {
		t.Errorf("report-all choice/when:\n got: %s\nwant: %s", got, want)
	}

	opTree, err := datatree.ParseOp(mod, datatree.FormatJSONIETF, datatree.OpTypeRPC, []byte(`{"m:run":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	gotOp, err := opTree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsReportAll})
	if err != nil {
		t.Fatal(err)
	}
	if string(gotOp) != `{"m:run":{"tries":3}}` {
		t.Errorf("report-all op = %s, want {\"m:run\":{\"tries\":3}}", gotOp)
	}
}

func TestWithDefaultsReportAllTagged(t *testing.T) {
	const modSrc = `module m {
  yang-version 1.1;
  namespace "urn:m";
  prefix m;
  import ietf-yang-metadata { prefix md; }
  md:annotation note { type string; }
  container c {
    leaf a { type uint8; default 1; }
    leaf b { type uint8; default 2; }
    leaf u { type union { type uint8; type string; } default 1; }
    leaf-list ll { type uint8; ordered-by user; default 1; default 2; }
    list row {
      key k;
      leaf k { type uint8; }
      leaf v { type string; default "dv"; }
    }
  }
}`
	for _, wdCase := range []struct {
		name  string
		wdMod string
	}{
		{"explicit md:annotation default", withDefaultsExplicitAnnotYANG},
		{"standard RFC 6243 without md:annotation", withDefaultsRFC6243YANG},
	} {
		t.Run(wdCase.name, func(t *testing.T) {
			ctx := loadWDModules(t, []string{ietfYangMetadataYANG, wdCase.wdMod, modSrc})
			doc := `{"m:c":{"a":1,"@a":{"m:note":"n1","ietf-netconf-with-defaults:default":true},"u":"1","ll":[1,9],"@ll":[{"m:note":"one"},null],"row":[{"k":1}]}}`
			tree, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, []byte(doc))
			if err != nil {
				t.Fatalf("ParseModules: %v", err)
			}
			if err := tree.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			gotJSON, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsReportAllTagged})
			if err != nil {
				t.Fatalf("Serialize JSON: %v", err)
			}
			wantJSON := `{"m:c":{"a":1,"@a":{"m:note":"n1","ietf-netconf-with-defaults:default":true},"b":2,"@b":{"ietf-netconf-with-defaults:default":true},"u":"1","ll":[1,9],"@ll":[{"m:note":"one","ietf-netconf-with-defaults:default":true},null],"row":[{"k":1,"v":"dv","@v":{"ietf-netconf-with-defaults:default":true}}]}}`
			if string(gotJSON) != wantJSON {
				t.Fatalf("tagged JSON:\n got: %s\nwant: %s", gotJSON, wantJSON)
			}

			// Re-parse tagged JSON and validate.
			reJSON, err := datatree.ParseModules(ctx.Modules(), datatree.FormatJSONIETF, gotJSON)
			if err != nil {
				t.Fatalf("reparse tagged JSON: %v", err)
			}
			if err := reJSON.Validate(); err != nil {
				t.Fatalf("validate reparsed JSON: %v", err)
			}

			gotXML, err := tree.SerializeWithOptions(datatree.FormatXML, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsReportAllTagged})
			if err != nil {
				t.Fatalf("Serialize XML: %v", err)
			}
			if !strings.Contains(string(gotXML), `ncwd:default="true"`) {
				t.Fatalf("expected ncwd:default=\"true\" in XML, got %s", gotXML)
			}
			// Re-parse tagged XML and validate.
			reXML, err := datatree.ParseModules(ctx.Modules(), datatree.FormatXML, gotXML)
			if err != nil {
				t.Fatalf("reparse tagged XML: %v\nxml=%s", err, gotXML)
			}
			if err := reXML.Validate(); err != nil {
				t.Fatalf("validate reparsed XML: %v", err)
			}
			// Non-mutating check: caller tree still has no added leaf b.
			orig, err := tree.Serialize(datatree.FormatJSONIETF)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(orig), `"b":2`) {
				t.Fatalf("report-all-tagged mutated caller tree: %s", orig)
			}
		})
	}
}

func TestSerializeWithOptionsErrors(t *testing.T) {
	const modSrc = `module m { namespace "urn:m"; prefix m; leaf a { type string; } }`
	ctx := loadWDModules(t, []string{modSrc})
	mod, err := ctx.Schema("m")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := datatree.Parse(mod, datatree.FormatJSONIETF, []byte(`{"m:a":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.SerializeWithOptions(datatree.FormatJSONIETF, datatree.SerializeOptions{WithDefaults: datatree.WithDefaultsMode(99)}); err == nil {
		t.Fatal("expected error for invalid WithDefaultsMode")
	}
	if _, err := tree.SerializeWithOptions(datatree.Format(99), datatree.SerializeOptions{}); err == nil {
		t.Fatal("expected error for invalid Format")
	}
}
