// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 signalbreak-labs

package datatree_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/signalbreak-labs/cambium/go/cambium"
	"github.com/signalbreak-labs/cambium/go/datatree"
)

func indexRows(n int, fn func(i int) string) string {
	out := make([]string, n)
	for i := range n {
		out[i] = fn(i)
	}
	return strings.Join(out, ",")
}

func TestXPathIndexPredicates(t *testing.T) {
	const count = 30
	rows := indexRows(count, func(i int) string {
		opt := ""
		if i == 15 {
			opt = `,"opt":"present"`
		}
		grp := "g0"
		if i == 10 || i == 14 || i == 20 {
			grp = "g1"
		}
		return fmt.Sprintf(`{"j":"j%d","k":"k%02d","tag":"t%02d","num":%d,"dec":"%d.0","str":"%02d","grp":"%s","v":"v%02d"%s}`,
			i%3, i, i, i, i, i, grp, i, opt)
	})
	ll := indexRows(count, func(i int) string {
		return fmt.Sprintf(`"v%02d"`, i)
	})
	schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {
  key "j k";
  ordered-by user;
  leaf j { type string; }
  leaf k { type string; }
  leaf tag { type string; }
  leaf num { type uint32; }
  leaf dec { type decimal64 { fraction-digits 2; } }
  leaf str { type string; }
  leaf grp { type string; }
  leaf opt { type string; }
  leaf v { type string; }
 }
 leaf-list ll { ordered-by user; type string; }
 leaf sel { type string; }
 container c {
  leaf next { type string; }
  leaf j { type string; }
  leaf want { type string; }
  leaf missing { type string; }
  leaf llwant { type string; }
  must "/m:l[m:k=current()/m:next]/m:v = 'v15'";
  must "/m:l[m:j=current()/m:j][m:k=current()/m:next]/m:v = 'v15'";
  must "/m:l[m:j=current()/m:j and m:k=current()/m:next]/m:v = 'v15'";
  must "/m:l[current()/m:next = m:k]/m:v = 'v15'";
  must "/m:l[m:k = ../m:sel]/m:v = 'v15'";
  must "/m:l[m:k = 'k15']/m:v = 'v15'";
  must "/m:l[m:tag = current()/m:want]/m:v = 'v15'";
  must "/m:ll[. = current()/m:llwant] = 'v15'";
  must "/m:ll[. = 'v15'] = 'v15'";
  must "not(/m:l[m:k = current()/m:missing])";
  must "/m:l[m:num = 7]/m:v = 'v07'";
  must "/m:l[m:dec = 7]/m:v = 'v07'";
  must "/m:l[m:str = 7]/m:v = 'v07'";
  must "not(/m:l[m:k = 0 div 0])";
  must "/m:l[m:opt = false()]/m:k = 'k00'";
  must "count(/m:l[m:opt = false()]) = 29";
  must "count(/m:l[m:opt = true()]) = 1 and /m:l[m:opt = true()]/m:k = 'k15'";
  must "/m:l[m:grp = 'g1'][2]/m:k = 'k14'";
  must "/m:l[m:grp = 'g1'][last()]/m:k = 'k20'";
  must "/m:l[m:grp = 'g1' and position() = 15]/m:k = 'k14'";
 }
}`
	doc := fmt.Sprintf(`{"m:l":[%s],"m:ll":[%s],"m:sel":"k15","m:c":{"next":"k15","j":"j0","want":"t15","llwant":"v15"}}`, rows, ll)

	mods := []cambium.Module{loadModSrc(t, schema, "m")}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestXPathIndexIdentityAndInstanceID(t *testing.T) {
	const count = 30
	idRows := indexRows(count, func(i int) string {
		if i == 1 {
			return `{"k":"m:i1","s":"p:i1","v":"hit"}`
		}
		return fmt.Sprintf(`{"k":"m:i%d","s":"p:i%d","v":"miss"}`, i, i)
	})
	// Note: in JSON_IETF, identityref values use module name "m:" (or omitted for local module),
	// while XPath literals and string comparisons use module prefix "p:".
	targetRows := indexRows(count, func(i int) string {
		return fmt.Sprintf(`{"k":"%02d"}`, i)
	})
	iidRows := indexRows(count, func(i int) string {
		return fmt.Sprintf(`{"k":"/m:t[k='%02d']","v":"v%02d"}`, i, i)
	})
	ids := strings.ReplaceAll(indexRows(count, func(i int) string {
		return fmt.Sprintf("identity i%d { base base; }", i)
	}), ",", " ")
	schema := fmt.Sprintf(`module m {
 yang-version 1.1; namespace "urn:m"; prefix p;
 identity base;
 %s
 list idl {
  key k;
  leaf k { type identityref { base base; } }
  leaf s { type string; }
  leaf v { type string; }
 }
 list t { key k; leaf k { type string; } }
 list iil {
  key k;
  leaf k { type instance-identifier { require-instance false; } }
  leaf v { type string; }
 }
 container c {
  leaf idref { type identityref { base base; } }
  leaf idstr { type string; }
  leaf iiref { type instance-identifier { require-instance false; } }
  leaf iistr { type string; }
  leaf numstr { type string; }
  must "/p:idl[p:k = 'i15']/p:v = 'miss'";
  must "/p:idl[p:k = 'p:i15']/p:v = 'miss'";
  must "/p:idl[p:k = 'i1']/p:v = 'hit'";
  must "/p:idl[p:k = 'p:i1']/p:v = 'hit'";
  must "/p:idl[p:k = current()/p:idstr]/p:v = 'hit'";
  must "/p:idl[p:k = current()/p:idref]/p:v = 'hit'";
  must "/p:idl[p:s = current()/p:idref]/p:v = 'hit'";
  must "/p:iil[p:k = '/p:t[p:k=\"07\"]']/p:v = 'v07'";
  must "/p:iil[p:k = current()/p:iiref]/p:v = 'v07'";
  must "/p:iil[p:k = current()/p:iistr]/p:v = 'v07'";
  must "/p:t[p:k = number(current()/p:numstr)]/p:k = '07'";
 }
}`, ids)
	doc := fmt.Sprintf(`{"m:idl":[%s],"m:t":[%s],"m:iil":[%s],"m:c":{"idref":"i1","idstr":"p:i1","iiref":"/m:t[k='07']","iistr":"/m:t[k='07']","numstr":" 7 "}}`,
		idRows, targetRows, iidRows)

	mods := []cambium.Module{loadModSrc(t, schema, "m")}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestXPathIndexNumericWhitespaceAndIdentityLiteral(t *testing.T) {
	const count = 30
	rows := indexRows(count, func(i int) string {
		if i == 7 {
			return `{"k":" 7 ","v":"hit"}`
		}
		return fmt.Sprintf(`{"k":"%02d","v":"miss"}`, i)
	})
	schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {
  key k;
  leaf k { type string; }
  leaf v { type string; }
 }
 container c {
  must "/m:l[m:k = 7]/m:v = 'hit'";
 }
}`
	mods := []cambium.Module{loadModSrc(t, schema, "m")}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, fmt.Sprintf(`{"m:l":[%s],"m:c":{}}`, rows))
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestXPathIndexOpenUnionAndDefaults(t *testing.T) {
	const count = 30
	entries := indexRows(count, func(i int) string {
		return fmt.Sprintf(`{"k":"%d.00","next":"%d.0"}`, i, (i+1)%count)
	})
	schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 leaf-list d { type decimal64 { fraction-digits 2; } }
 list l {
  key k;
  leaf k { type union { type leafref { path "/m:d"; } type string; } }
  leaf next { type string; }
  leaf def { type string; default "x"; }
  leaf cond { type string; default "y"; when "/m:l[m:def = 'x']"; }
  must "/m:l[m:k = current()/m:next]";
 }
}`
	ds := indexRows(count, func(i int) string { return fmt.Sprintf(`"%d.0"`, i) })
	doc := fmt.Sprintf(`{"m:d":[%s],"m:l":[%s]}`, ds, entries)
	mods := []cambium.Module{loadModSrc(t, schema, "m")}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults: %v", err)
	}
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestXPathIndexDummyChildAndHiding(t *testing.T) {
	const count = 30
	rows := indexRows(count, func(i int) string {
		return fmt.Sprintf(`{"k":"k%02d","opt":"val%02d"}`, i, i)
	})
	stateRows := indexRows(count, func(i int) string {
		return fmt.Sprintf(`{"k":"k%02d"}`, i)
	})
	schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {
  key k;
  leaf k { type string; }
  leaf opt {
   type string;
   when "/m:l[m:opt = '']";
  }
 }
 list st {
  config false;
  key k;
  leaf k { type string; }
 }
 choice ch {
  case a {
   when "not(/m:hidden[m:k = 'k15'])";
   list hidden {
    key k;
    leaf k { type string; }
   }
   leaf trigger {
    type string;
   }
  }
 }
 container c {
  must "not(/m:st[m:k = 'k15'])";
 }
}`
	doc := fmt.Sprintf(`{"m:l":[%s],"m:st":[%s],"m:hidden":[%s],"m:trigger":"ok","m:c":{}}`, rows, stateRows, stateRows)
	mods := []cambium.Module{loadModSrc(t, schema, "m")}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, doc)
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestXPathIndexStrictShortCircuit(t *testing.T) {
	const count = 30
	rows := indexRows(count, func(i int) string {
		return fmt.Sprintf(`{"k":"k%02d"}`, i)
	})
	strict := datatree.ValidationOptions{StrictValidation: true}

	t.Run("second predicate skipped when first matches nothing", func(t *testing.T) {
		schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l { key k; leaf k { type string; } }
 container c { must "not(/m:l[m:k = 'nonexistent'][bit-is-set('up', 'up')])"; }
}`
		mods := []cambium.Module{loadModSrc(t, schema, "m")}
		tree := parseModules(t, mods, datatree.FormatJSONIETF, fmt.Sprintf(`{"m:l":[%s],"m:c":{}}`, rows))
		if err := tree.ValidateWithOptions(strict); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("first conjunct errors before indexable conjunct", func(t *testing.T) {
		schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l { key k; leaf k { type string; } }
 container c { must "not(/m:l[bit-is-set('up', 'up') and m:k = 'nonexistent'])"; }
}`
		mods := []cambium.Module{loadModSrc(t, schema, "m")}
		tree := parseModules(t, mods, datatree.FormatJSONIETF, fmt.Sprintf(`{"m:l":[%s],"m:c":{}}`, rows))
		if err := tree.ValidateWithOptions(strict); !errors.Is(err, datatree.ErrUnsupportedValidation) {
			t.Fatalf("expected ErrUnsupportedValidation, got %v", err)
		}
	})
}

func TestXPathIndexConditionalDefaultChild(t *testing.T) {
	const count = 30
	rows := indexRows(count, func(i int) string {
		if i == 15 {
			return fmt.Sprintf(`{"k":"k%02d","on":"1"}`, i)
		}
		return fmt.Sprintf(`{"k":"k%02d"}`, i)
	})
	schema := `module m {
 yang-version 1.1; namespace "urn:m"; prefix m;
 list l {
  key k;
  leaf k { type string; }
  leaf on { type string; }
  leaf def-leaf {
   type string;
   default "x";
   when "../m:on";
  }
 }
 container c {
  leaf hit {
   type string;
   default "yes";
   when "count(/m:l[m:def-leaf = 'x']) = 1";
  }
 }
}`
	mods := []cambium.Module{loadModSrc(t, schema, "m")}
	tree := parseModules(t, mods, datatree.FormatJSONIETF, fmt.Sprintf(`{"m:l":[%s],"m:c":{}}`, rows))
	if err := tree.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults: %v", err)
	}
	n, ok := tree.Find("/c/hit")
	if !ok {
		t.Fatal("expected /c/hit default to be applied")
	}
	if got, _ := n.LeafValue(); got != `"yes"` {
		t.Fatalf("got /c/hit = %s, want %q", got, `"yes"`)
	}
}
