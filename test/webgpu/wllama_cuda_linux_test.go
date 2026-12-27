//go:build cuda && cgo

package webgpu_test

import "github.com/adrianliechti/scout/gpu/cuda"

func init() { wllamaDrivers["cuda"] = cuda.New }
