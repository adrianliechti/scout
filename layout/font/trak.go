package font

import "sort"

// The horizontal AAT trak table specifies extra spacing in font units
// at a series of sizes. The default (track 0) is used even for text with
// no CSS letter spacing, e.g. in the macOS system font.
type trackPoint struct {
	size, spacing float64
}

func readTracking(b []byte) []trackPoint {
	if len(b) < 12 || u32(b, 0) != 0x10000 || u16(b, 4) != 0 {
		return nil
	}
	p := int(u16(b, 6))
	if p < 12 || p+8 > len(b) {
		return nil
	}
	n, count := int(u16(b, p)), int(u16(b, p+2))
	sizes := int(u32(b, p+4))
	if p+8+n*8 > len(b) || count == 0 || sizes < 0 || sizes > len(b)-4*count {
		return nil
	}
	for i := p + 8; i < p+8+n*8; i += 8 {
		// Some system faces have a single, non-zero track (PingFang SC).
		if n > 1 && u32(b, i) != 0 {
			continue
		}
		values := int(u16(b, i+6))
		if values+2*count > len(b) {
			return nil
		}
		points := make([]trackPoint, count)
		for j := range points {
			size := fixed1616(b, sizes+j*4)
			if size < 0 || j > 0 && size <= points[j-1].size {
				return nil
			}
			points[j] = trackPoint{size, float64(i16(b, values+j*2))}
		}
		return points
	}
	return nil
}

func (f *Font) tracking(size float64) float64 {
	if len(f.trak) == 0 {
		return 0
	}
	size = f.adjustedSize(size)
	return trackAt(f.trak, size) * size / f.upem
}

func trackAt(points []trackPoint, size float64) float64 {
	i := sort.Search(len(points), func(i int) bool { return points[i].size >= size })
	if i == 0 {
		return points[0].spacing
	}
	a := points[i-1]
	if i == len(points) {
		return a.spacing
	}
	b := points[i]
	return a.spacing + (b.spacing-a.spacing)*(size-a.size)/(b.size-a.size)
}
