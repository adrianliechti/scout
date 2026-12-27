package browser

import (
	"fmt"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// @font-feature-values assigns names to OpenType features per family.
// The scope holds the definitions of the active rules in source order.
type featureName struct{ kind, name string }
type featureBlock struct {
	kind    string
	entries []featureEntry
}
type featureEntry struct {
	name, text string
	features   []font.Feature
}

func parseFeatureBlocks(body []cssValue) []featureBlock {
	var out []featureBlock
	for _, block := range cssParseBlock(body, true) {
		if block == nil || !block.at || !block.hasBody || len(cssTrimWS(block.prelude)) != 0 {
			continue
		}
		b := featureBlock{kind: block.name}
		for _, declaration := range cssSplitSeq(block.srcBody, tkSemicolon) {
			vals := cssTrimWS(declaration)
			d, ok := cssParseDecl(vals)
			if !ok || d.important {
				continue
			}
			fs := alternateFeatures(block.name, d.value)
			if len(fs) == 0 {
				continue
			}
			// Custom identifiers are case-sensitive, unlike property names.
			name := vals[0].tok.value
			text := strings.TrimSpace(cssSerializeValues(d.value))
			b.entries = append(b.entries, featureEntry{name, text, fs})
		}
		if len(b.entries) != 0 {
			out = append(out, b)
		}
	}
	return out
}

func (r *cssRule) featureText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "@font-feature-values %s { ", r.prelude)
	for _, block := range r.features {
		fmt.Fprintf(&b, "@%s { ", block.kind)
		for _, e := range block.entries {
			fmt.Fprintf(&b, "%s: %s; ", cssEscapeIdent(e.name), e.text)
		}
		b.WriteString("} ")
	}
	b.WriteString("}")
	return b.String()
}

// Keep one set of aliases per rule, even in long family lists. Later
// rules extend or replace the earlier rules one alias at a time.
type featureValues map[string][]map[featureName][]font.Feature

func (sc *cssScope) addFeatureValues(r *cssRule) {
	if len(r.features) == 0 {
		return
	}
	aliases := map[featureName][]font.Feature{}
	for _, block := range r.features {
		for _, e := range block.entries {
			aliases[featureName{block.kind, e.name}] = e.features
		}
	}
	if sc.fontValues == nil {
		sc.fontValues = &featureValues{}
	}
	for _, family := range lyFamilies(r.prelude) {
		k := strings.ToLower(family)
		(*sc.fontValues)[k] = append((*sc.fontValues)[k], aliases)
	}
}

func alternateFeatures(kind string, vals []cssValue) []font.Feature {
	var nums []int
	for _, v := range vals {
		if v.isWS() {
			continue
		}
		if !v.isToken(tkNumber) || !v.tok.isInt || v.tok.num < 0 || v.tok.num > 65535 {
			return nil
		}
		nums = append(nums, int(v.tok.num))
	}
	switch kind {
	case "styleset":
		var fs []font.Feature
		for _, n := range nums {
			if n > 0 && n <= 99 {
				fs = append(fs, font.Feature{Tag: fmt.Sprintf("ss%02d", n), Value: 1})
			}
		}
		return fs
	case "character-variant":
		if len(nums) == 0 || len(nums) > 2 || nums[0] < 1 || nums[0] > 99 {
			return nil
		}
		value := 1
		if len(nums) == 2 {
			value = nums[1]
		}
		return []font.Feature{{Tag: fmt.Sprintf("cv%02d", nums[0]), Value: value}}
	}
	if len(nums) != 1 {
		return nil
	}
	switch kind {
	case "swash":
		return []font.Feature{{Tag: "swsh", Value: nums[0]}, {Tag: "cswh", Value: nums[0]}}
	case "stylistic":
		return []font.Feature{{Tag: "salt", Value: nums[0]}}
	case "ornaments":
		return []font.Feature{{Tag: "ornm", Value: nums[0]}}
	case "annotation":
		return []font.Feature{{Tag: "nalt", Value: nums[0]}}
	}
	return nil
}

// forFamily resolves the names after font matching, so a fallback face
// never gets another family's alternates. Explicit font-feature-settings
// win, including a feature turned off.
func (ff fontFeatures) forFamily(family string) fontFeatures {
	if ff.values == nil || len((*ff.values)[family]) == 0 {
		return ff
	}
	var fs []font.Feature
	for _, v := range cssParseComponents(ff.alternates) {
		if !v.fn {
			continue
		}
		kind := strings.ToLower(v.tok.value)
		for _, arg := range cssSplitSeq(v.children, tkComma) {
			if id := cssTrimWS(arg); len(id) == 1 && id[0].isToken(tkIdent) {
				key := featureName{kind, id[0].tok.value}
				for _, rule := range slices.Backward((*ff.values)[family]) {
					if values := rule[key]; len(values) > 0 {
						fs = append(fs, values...)
						break
					}
				}
			}
		}
	}
	for _, explicit := range layout.ParseFeatures(ff.settings) {
		fs = slices.DeleteFunc(fs, func(f font.Feature) bool { return f.Tag == explicit.Tag })
	}
	ff.set = font.JoinFeatureSets(font.FeatureSet(fs), ff.set)
	return ff
}
