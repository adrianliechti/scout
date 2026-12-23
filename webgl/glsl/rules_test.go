package glsl

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

var testLimits = Limits{VertexAttribs: 16, VertexUniformVectors: 4096, FragmentUniformVectors: 1024, VaryingVectors: 30, VertexTextures: 16, FragmentTextures: 16,
	CombinedTextures: 32, DrawBuffers: 8, VertexBlocks: 16, FragmentBlocks: 16, CombinedBlocks: 32, BlockSize: 65536, MinOffset: -8, MaxOffset: 7}

// TestRules compiles and links the shaders of testdata/rules.txt, which must
// be valid or not as in Chrome (testdata/chrome.mjs records what it says).
func TestRules(t *testing.T) {
	b, err := os.ReadFile("testdata/rules.json")
	if err != nil {
		t.Fatal(err)
	}
	var rules []struct {
		Rule    string
		Sources []string
		OK      bool
		Log     string
	}
	if err := json.Unmarshal(b, &rules); err != nil {
		t.Fatal(err)
	}
	exts := map[string]bool{"GL_OES_standard_derivatives": true, "GL_EXT_shader_texture_lod": true, "GL_EXT_frag_depth": true, "GL_EXT_draw_buffers": true}
	logs := 0
	for _, r := range rules {
		two := r.Rule[0] < 'a'
		var shaders []*Shader
		var err error
		for i, src := range r.Sources {
			o := Options{Fragment: r.Rule[i]|32 == 'f', WebGL2: two, Limits: testLimits}
			if !two {
				o.Extensions = exts
			}
			var s *Shader
			if s, err = Compile(src, o); err != nil {
				break
			}
			shaders = append(shaders, s)
		}
		if err == nil && len(shaders) == 2 {
			_, err = Link(shaders[0], shaders[1], LinkOptions{Limits: testLimits, WebGL2: two})
		}
		first, _, _ := strings.Cut(r.Log, "\n")
		if (err == nil) != r.OK {
			t.Errorf("%s\n\tscout:  %v\n\tChrome: %v %s", r.Rule, err, r.OK, first)
		} else if err != nil && err.Error() != first {
			logs++
			t.Logf("%s\n\tscout:  %v\n\tChrome: %s", r.Rule, err, first)
		}
	}
	t.Logf("%d of %d have another log", logs, len(rules))
}
