package shader

import (
	"math"
	"math/bits"
)

// BitOperation evaluates an integer built-in on a single component.
func BitOperation(name string, x uint32, signed bool) uint32 {
	switch name {
	case "countOneBits":
		return uint32(bits.OnesCount32(x))
	case "countLeadingZeros":
		return uint32(bits.LeadingZeros32(x))
	case "countTrailingZeros":
		return uint32(bits.TrailingZeros32(x))
	case "reverseBits":
		return bits.Reverse32(x)
	case "firstLeadingBit":
		if signed && int32(x) < 0 {
			x = ^x
		}
		return uint32(31 - bits.LeadingZeros32(x))
	case "firstTrailingBit":
		if x == 0 {
			return math.MaxUint32
		}
		return uint32(bits.TrailingZeros32(x))
	}
	panic("unknown integer operation")
}

// PackByte converts a raw scalar to one component of a 4x8 packed word.
func PackByte(name string, x uint32) uint32 {
	switch name {
	case "pack4xI8Clamp":
		x = uint32(max(-128, min(127, int32(x))))
	case "pack4xU8Clamp":
		x = min(x, 255)
	case "pack4x8unorm":
		x = uint32(math.Floor(float64(max(0, min(1, funbits(x)))*255) + 0.5))
	case "pack4x8snorm":
		x = uint32(int32(math.Floor(float64(max(-1, min(1, funbits(x)))*127) + 0.5)))
	}
	return x & 255
}

// UnpackByte returns a component of a packed word as raw scalar bits.
func UnpackByte(name string, x uint32, i int) uint32 {
	v := byte(x >> (8 * i))
	switch name {
	case "unpack4xI8":
		return uint32(int8(v))
	case "unpack4x8unorm":
		return fbits(float32(v) / 255)
	case "unpack4x8snorm":
		return fbits(max(-1, float32(int8(v))/127))
	}
	return uint32(v)
}

// DotPacked computes the four products in a widened integer type.
func DotPacked(x, y uint32, signed bool) uint32 {
	var sum uint32
	for range 4 {
		if signed {
			sum += uint32(int32(int8(x)) * int32(int8(y)))
		} else {
			sum += (x & 255) * (y & 255)
		}
		x, y = x>>8, y>>8
	}
	return sum
}

// BitMask clips a dynamic bit field to the word. Constants outside the
// same range have already been diagnosed by the WGSL front end.
func BitMask(offset, count uint32) uint32 {
	offset = min(offset, 32)
	count = min(count, 32-offset)
	return (uint32(1)<<count - 1) << offset
}

func ExtractBits(word, offset, count uint32, signed bool) uint32 {
	offset = min(offset, 32)
	count = min(count, 32-offset)
	if count == 0 {
		return 0
	}
	v := word << (32 - offset - count)
	if signed {
		return uint32(int32(v) >> (32 - count))
	}
	return v >> (32 - count)
}
