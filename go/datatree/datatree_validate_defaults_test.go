// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

func assertValidateNoMutation(t *testing.T, tree *datatree.Tree, wantErr string) {
	t.Helper()
	before, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize before Validate: %v", err)
	}
	verr := tree.Validate()
	after, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize after Validate: %v", err)
	}
	if string(before) != string(after) {
		t.Fatalf("Validate mutated tree:\n before: %s\n  after: %s", before, after)
	}
	if wantErr == "" && verr != nil {
		t.Fatalf("Validate unexpectedly failed: %v", verr)
	}
	if wantErr != "" && (verr == nil || !strings.Contains(verr.Error(), wantErr)) {
		t.Fatalf("Validate error = %v, want substring %q", verr, wantErr)
	}
}

func TestValidateSeesDefaultsWithoutMutation(t *testing.T) {
	for name, tc := range map[string]struct {
		schema string
		doc    string
		want   string
	}{
		"must sees absent sibling default pass": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf d { type string; default "x"; }
 leaf eq { type string; must "../d = 'x'"; }
}`,
			doc:  `{"m:eq":"a"}`,
			want: "",
		},
		"must sees absent sibling default fail": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf d { type string; default "x"; }
 leaf ne { type string; must "not(../d = 'x')"; }
}`,
			doc:  `{"m:ne":"a"}`,
			want: "must condition",
		},
		"when sees absent sibling default fail": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf a { type string; default "a"; }
 leaf b { type string; when "not(../a)"; }
}`,
			doc:  `{"m:b":"x"}`,
			want: "when condition",
		},
		"must on active default leaf fails": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode { type string; }
 leaf d { type string; default "bad"; must "../mode = 'allow'"; }
}`,
			doc:  `{"m:mode":"deny"}`,
			want: "must condition",
		},
		"must on inactive default leaf skipped": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode { type string; }
 leaf d { type string; default "bad"; when "../mode = 'on'"; must "../mode = 'allow'"; }
}`,
			doc:  `{"m:mode":"off"}`,
			want: "",
		},
		"leafref targets absent active default": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf target { type string; default "auto"; }
 leaf ref { type leafref { path "../target"; } }
}`,
			doc:  `{"m:ref":"auto"}`,
			want: "",
		},
		"leafref rejects inactive default target": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf on { type boolean; }
 leaf target { type string; default "auto"; when "../on = 'true'"; }
 leaf ref { type leafref { path "../target"; } }
}`,
			doc:  `{"m:on":false,"m:ref":"auto"}`,
			want: "no matching instance",
		},
		"instance-identifier targets absent active default": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf target { type string; default "auto"; }
 leaf ref { type instance-identifier; }
}`,
			doc:  `{"m:ref":"/m:target"}`,
			want: "",
		},
		"instance-identifier rejects inactive default target": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf on { type boolean; }
 leaf target { type string; default "auto"; when "../on = 'true'"; }
 leaf ref { type instance-identifier; }
}`,
			doc:  `{"m:on":false,"m:ref":"/m:target"}`,
			want: "non-existent instance",
		},
		"active default leafref missing target fails": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf target { type string; }
 leaf ref { type leafref { path "../target"; } default "auto"; }
}`,
			doc:  `{}`,
			want: "no matching instance",
		},
		"active default instance-identifier missing target fails": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf target { type string; }
 leaf ref { type instance-identifier; default "/m:target"; }
}`,
			doc:  `{}`,
			want: "non-existent instance",
		},
		"union member decided by absent default": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf dec { type decimal64 { fraction-digits 2; } default 2.5; }
 leaf w { type union { type leafref { path /m:dec; } type int8; } }
}`,
			doc:  `{"m:w":"2.50"}`,
			want: "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			mod := loadModSrc(t, tc.schema, "m")
			tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, tc.doc)
			assertValidateNoMutation(t, tree, tc.want)

			// Calling Validate before and after ApplyDefaults produces the same verdict.
			if err := tree.ApplyDefaults(); err != nil {
				t.Fatalf("ApplyDefaults: %v", err)
			}
			assertValidateNoMutation(t, tree, tc.want)
		})
	}
}

func TestValidateSeesAbsentNonPresenceContainers(t *testing.T) {
	for name, tc := range map[string]struct {
		schema string
		doc    string
		want   string
	}{
		"must on absent NP container pass": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode { type string; }
 container np { must "../mode = 'ok'"; }
}`,
			doc:  `{"m:mode":"ok"}`,
			want: "",
		},
		"must on absent NP container fail": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf mode { type string; }
 container np { must "../mode = 'ok'"; }
}`,
			doc:  `{"m:mode":"bad"}`,
			want: "must condition",
		},
		"sibling must sees absent NP container and nested defaults": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container np { leaf d { type string; default "hello"; } }
 container outer { container inner { leaf d { type string; default "nested"; } } }
 leaf check { type string; must "../np and ../np/d = 'hello' and ../outer/inner/d = 'nested'"; }
}`,
			doc:  `{"m:check":"x"}`,
			want: "",
		},
		"when false on absent NP container disables must, mandatory, and defaults": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf on { type boolean; }
 container np {
  when "../on = 'true'";
  must "false()";
  leaf req { type string; mandatory true; }
  leaf d { type string; default "hello"; }
 }
 leaf check { type string; must "not(../np) and not(../np/d)"; }
}`,
			doc:  `{"m:on":false,"m:check":"x"}`,
			want: "",
		},
		"when true via default on absent NP container enables must and child defaults": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf on { type boolean; default true; }
 container np {
  when "../on = 'true'";
  must "d = 'hello'";
  leaf d { type string; default "hello"; }
  leaf req { type string; mandatory true; }
 }
}`,
			doc:  `{}`,
			want: "missing mandatory node /np/req",
		},
		"absent NP container in default choice case is active": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 choice ch {
  default a;
  case a {
   container np {
    must "false()";
    leaf d { type string; default "hello"; }
   }
  }
  case b {
   leaf other { type string; }
  }
 }
}`,
			doc:  `{}`,
			want: "must condition",
		},
		"absent NP container in unselected choice case is inactive": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 choice ch {
  default a;
  case a {
   container np {
    must "false()";
    leaf d { type string; default "hello"; }
   }
  }
  case b {
   leaf other { type string; }
  }
 }
 leaf check { type string; must "not(../np) and not(../np/d)"; }
}`,
			doc:  `{"m:other":"x","m:check":"ok"}`,
			want: "",
		},
		"absent NP container in choice without default case is inactive": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 choice ch {
  case a {
   container np { must "false()"; }
  }
  case b {
   leaf other { type string; }
  }
 }
}`,
			doc:  `{}`,
			want: "",
		},
		"absent presence container is not materialized": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 container pc {
  presence "enable pc";
  must "false()";
  leaf d { type string; default "hello"; }
 }
 leaf check { type string; must "not(../pc) and not(../pc/d)"; }
}`,
			doc:  `{"m:check":"ok"}`,
			want: "",
		},
		"empty NP container in unselected case dropped in validation view": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 choice c {
  default two;
  case one { container a { leaf x { type string; } } }
  case two { leaf b { type string; default "q"; } }
 }
 leaf r { type instance-identifier; }
}`,
			doc:  `{"m:a":{},"m:r":"/m:a"}`,
			want: "non-existent instance",
		},
		"explicit empty NP container in second choice case still reports conflict": {
			schema: `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 choice c {
  case one { container a { leaf x { type string; } } }
  case two { leaf b { type string; } }
 }
}`,
			doc:  `{"m:a":{},"m:b":"x"}`,
			want: "data for both cases",
		},
	} {
		t.Run(name, func(t *testing.T) {
			mod := loadModSrc(t, tc.schema, "m")
			tree := parseModules(t, []cambium.Module{mod}, datatree.FormatJSONIETF, tc.doc)
			assertValidateNoMutation(t, tree, tc.want)
		})
	}
}

func TestSubmoduleDefaultPrefixScoping(t *testing.T) {
	srcs := map[string]string{
		"a": `module a {
 yang-version 1.1; namespace "urn:a"; prefix a;
 identity base;
 identity id-a { base base; }
}`,
		"b": `module b {
 yang-version 1.1; namespace "urn:b"; prefix b;
 import a { prefix a; }
 identity id-b { base a:base; }
}`,
		"c": `module c {
 yang-version 1.1; namespace "urn:c"; prefix c;
 import a { prefix a; }
 identity id-c { base a:base; }
 container top { leaf v { type string; default "ok"; } }
}`,
		"main": `module main {
 yang-version 1.1; namespace "urn:main"; prefix m;
 import a { prefix x; }
 include part;
 leaf via-typedef { type part-id; }
}`,
		"part": `submodule part {
 yang-version 1.1; belongs-to main { prefix m; }
 import a { prefix ab; }
 import b { prefix x; }
 import c { prefix cp; }
 typedef part-id {
  type identityref { base ab:base; }
  default "x:id-b";
 }
 grouping g {
  leaf refined { type identityref { base ab:base; } }
 }
 leaf sub-leaf-b { type identityref { base ab:base; } default "x:id-b"; }
 leaf sub-leaf-c { type identityref { base ab:base; } default "cp:id-c"; }
 leaf iid-prefixed { type instance-identifier; default "/cp:top/cp:v"; }
 leaf iid-modname { type instance-identifier; default "/c:top/c:v"; }
 uses g {
  refine refined { default "x:id-b"; }
 }
}`,
	}
	mods := loadModuleFiles(t, srcs, "a", "b", "c", "main")
	tree := parseModules(t, mods, datatree.FormatJSONIETF, `{}`)
	assertValidateNoMutation(t, tree, "")
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults: %v", err)
	}
	got, err := tree.Serialize(datatree.FormatJSONIETF)
	if err != nil {
		t.Fatalf("Serialize: %v", err)
	}
	const want = `{"main:sub-leaf-b":"b:id-b","main:sub-leaf-c":"c:id-c","main:iid-prefixed":"/c:top/v","main:iid-modname":"/c:top/v","main:refined":"b:id-b","main:via-typedef":"b:id-b"}`
	if string(got) != want {
		t.Fatalf("ApplyDefaults output:\n got: %s\nwant: %s", got, want)
	}
	assertValidateNoMutation(t, tree, "")
}
