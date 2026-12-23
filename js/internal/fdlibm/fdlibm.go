// The functions of this package are ported from V8's src/base/ieee754.cc
// (version 12.4), which is adapted from fdlibm
// (http://www.netlib.org/fdlibm) and FreeBSD's msun:
//
// ====================================================
// Copyright (C) 1993-2004 by Sun Microsystems, Inc. All rights reserved.
//
// Developed at SunSoft, a Sun Microsystems, Inc. business.
// Permission to use, copy, modify, and distribute this
// software is freely granted, provided that this notice
// is preserved.
// ====================================================
//
// The original source code covered by the above license above has been
// modified significantly by Google Inc.
// Copyright 2016 the V8 project authors. All rights reserved.
//
// See LICENSE for both licenses.

// Package fdlibm has the functions of JavaScript's Math that ECMA-262 leaves
// to the implementation, with the results of V8 12.4 (Node 22) to the last
// bit, the same on every platform. Package math's differ from V8's, and
// between architectures.
//
// The steps and their order are those of ieee754.cc, whose comments explain
// the methods; reordering them changes results. Go may fuse x*y + z into one
// operation that rounds once, and does on ARM64, also when the product comes
// from a variable set before. A conversion prevents that, so every product is
// written float64(x*y), unless it is a factor or divided (see TestProducts).
//
// V8 takes sin and cos from glibc instead if it is built with
// V8_USE_LIBM_TRIG_FUNCTIONS, as Chrome's was; Node's is not. V8 15.1
// replaced most of these functions with LLVM's libc.
package fdlibm

import "math"

// words returns the high and the low half of x.
func words(x float64) (hi int32, lo uint32) {
	b := math.Float64bits(x)
	return int32(b >> 32), uint32(b)
}

// high returns the high half of x: its sign, exponent and first 20 bits.
func high(x float64) int32 { return int32(math.Float64bits(x) >> 32) }

// setHigh returns x with another high half.
func setHigh(x float64, hi int32) float64 {
	return math.Float64frombits(uint64(uint32(hi))<<32 | math.Float64bits(x)&0xffffffff)
}

// fromHigh returns the number with the high half hi and a low half of 0.
func fromHigh(hi int32) float64 { return math.Float64frombits(uint64(uint32(hi)) << 32) }

// clearLow returns x with a low half of 0.
func clearLow(x float64) float64 {
	return math.Float64frombits(math.Float64bits(x) &^ 0xffffffff)
}

// exp2 returns 2**n for a normal result.
func exp2(n int32) float64 { return math.Float64frombits(uint64(n+1023) << 52) }
