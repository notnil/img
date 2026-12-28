package jxl

import "math"

type matrix [3][3]float64

func (a matrix) mul(b matrix) (c matrix) {
	for y := range c {
		for x := range c[y] {
			for k := range 3 {
				c[y][x] += a[y][k] * b[k][x]
			}
		}
	}
	return c
}

func (a matrix) apply(v [3]float64) (o [3]float64) {
	for y := range o {
		o[y] = a[y][0]*v[0] + a[y][1]*v[1] + a[y][2]*v[2]
	}
	return o
}

func (a matrix) inverse() matrix {
	var c matrix
	for y := range c {
		for x := range c[y] {
			y1, y2, x1, x2 := (x+1)%3, (x+2)%3, (y+1)%3, (y+2)%3
			c[y][x] = a[y1][x1]*a[y2][x2] - a[y1][x2]*a[y2][x1]
		}
	}
	det := a[0][0]*c[0][0] + a[0][1]*c[1][0] + a[0][2]*c[2][0]
	if !(math.Abs(det) > 1e-10) {
		fail("bad primaries")
	}
	for y := range c {
		for x := range c[y] {
			c[y][x] /= det
		}
	}
	return c
}

func diagonal(v [3]float64) matrix { return matrix{{v[0]}, {0, v[1]}, {0, 0, v[2]}} }

func (c *Color) whitePoint() [2]float64 {
	switch c.White {
	case WhiteE:
		return [2]float64{1.0 / 3, 1.0 / 3}
	case WhiteDCI:
		return [2]float64{0.314, 0.351}
	case WhiteCustom:
		return [2]float64{float64(c.WhitePoint[0]), float64(c.WhitePoint[1])}
	}
	return [2]float64{0.3127, 0.3290}
}

func (c *Color) primaries() (p [3][2]float64) {
	switch c.Primaries {
	case Primaries2100:
		return [3][2]float64{{0.708, 0.292}, {0.170, 0.797}, {0.131, 0.046}}
	case PrimariesP3:
		return [3][2]float64{{0.680, 0.320}, {0.265, 0.690}, {0.150, 0.060}}
	case PrimariesCustom:
		for i := range p {
			p[i] = [2]float64{float64(c.PrimaryList[i][0]), float64(c.PrimaryList[i][1])}
		}
		return p
	}
	return [3][2]float64{{0.639998686, 0.330010138}, {0.300003784, 0.600003357}, {0.150002046, 0.059997204}}
}

// toXYZ is the matrix from linear RGB to XYZ, first relative to the white
// point of c and then adapted to D50.
func (c *Color) toXYZ() (own, d50 matrix) {
	w := c.whitePoint()
	if !(w[0] >= 0 && w[0] <= 1 && w[1] > 0 && w[1] <= 1) {
		fail("bad white point")
	}
	white := [3]float64{w[0] / w[1], 1, (1 - w[0] - w[1]) / w[1]}
	var m matrix
	for i, p := range c.primaries() {
		m[0][i], m[1][i], m[2][i] = p[0], p[1], 1-p[0]-p[1]
	}
	own = m.mul(diagonal(m.inverse().apply(white)))
	bradford := matrix{{0.8951, 0.2664, -0.1614}, {-0.7502, 1.7135, 0.0367}, {0.0389, -0.0685, 1.0296}}
	a, b := bradford.apply(white), bradford.apply([3]float64{0.96422, 1, 0.82521})
	for i := range a {
		if a[i] == 0 {
			fail("bad white point")
		}
		b[i] /= a[i]
	}
	return own, bradford.inverse().mul(diagonal(b)).mul(bradford).mul(own)
}

// A converter turns rows of XYB into the color space of the image.
type converter struct {
	bias     [3]float32 // cube roots
	offset   [3]float32
	gain     float32
	m        [9]float32
	transfer int
	gamma    float32
	pqScale  float32
	ootf     float32
	luma     [3]float32
}

func (m *Info) converter() *converter {
	c := &converter{gain: 255 / m.Intensity, transfer: m.Color.Transfer, gamma: m.Color.Gamma}
	for i, b := range m.opsin.bias {
		c.bias[i] = float32(math.Cbrt(float64(b)))
		c.offset[i] = b * c.gain
	}
	var k matrix
	for i, v := range m.opsin.matrix {
		k[i/3][i%3] = float64(v)
	}
	luma := [3]float64{0.2126, 0.7152, 0.0722}
	if m.Color.HasICC {
		// The profile cannot be applied, so this gives sRGB.
		c.transfer = TransferSRGB
	} else if !m.gray() && (m.Color.Primaries != PrimariesSRGB || m.Color.White != WhiteD65) {
		srgb := Color{Primaries: PrimariesSRGB, White: WhiteD65}
		_, from := srgb.toXYZ()
		own, to := m.Color.toXYZ()
		k = to.inverse().mul(from).mul(k)
		luma = own[1]
	}
	if m.gray() {
		k = matrix{luma, luma, luma}.mul(k)
	}
	for i := range c.m {
		c.m[i] = float32(k[i/3][i%3])
	}
	switch c.transfer {
	case TransferPQ:
		c.pqScale = m.Intensity / 10000
	case TransferHLG:
		c.ootf = float32(math.Pow(1.111, -math.Log2(float64(m.Intensity)/1000))/1.2 - 1)
		if abs(c.ootf) < 0.01 {
			c.ootf = 0
		}
	}
	for i, v := range luma {
		c.luma[i] = float32(v)
	}
	return c
}

var (
	srgbTop    = [5]float32{-5.135152395e-4, 5.287254571e-3, 3.903842876e-1, 1.474205315, 7.352629620e-1}
	srgbBottom = [5]float32{1.004519624e-2, 3.036675394e-1, 1.340816930, 9.258482155e-1, 2.424867759e-2}
)

func encodeSRGB(v float32) float32 {
	a := abs(v)
	if a < 0.0031308 {
		return v * 12.92
	}
	x := float32(math.Sqrt(float64(a)))
	p := &srgbTop
	q := &srgbBottom
	r := ((((p[4]*x+p[3])*x+p[2])*x+p[1])*x + p[0]) / ((((q[4]*x+q[3])*x+q[2])*x+q[1])*x + q[0])
	if v < 0 {
		return -r
	}
	return r
}

func (c *converter) encode(v float32) float32 {
	a := math.Abs(float64(v))
	var e float64
	switch c.transfer {
	case TransferSRGB:
		return encodeSRGB(v)
	case Transfer709:
		if v <= 0.018 {
			return v * 4.5
		}
		return float32(1.099*math.Pow(a, 0.45) - 0.099)
	case TransferDCI, TransferGamma:
		if v <= 1e-5 {
			return 0
		}
		g := 1 / 2.6
		if c.transfer == TransferGamma {
			g = float64(c.gamma)
		}
		return float32(math.Pow(a, g))
	case TransferPQ:
		p := math.Pow(a*float64(c.pqScale), 2610.0/16384)
		e = math.Pow((3424.0/4096+2413.0/128*p)/(1+2392.0/128*p), 2523.0/32)
	case TransferHLG:
		if a <= 1.0/12 {
			e = math.Sqrt(3 * a)
		} else {
			e = 0.17883277*math.Log(12*a-0.28466892) + 0.5599107295
		}
	default:
		return v
	}
	return float32(math.Copysign(e, float64(v)))
}

// rowScalar converts in place.
func (c *converter) rowScalar(x, y, b []float32) {
	y, b = y[:len(x)], b[:len(x)]
	m := &c.m
	for i := range x {
		l := y[i] + x[i] - c.bias[0]
		n := y[i] - x[i] - c.bias[1]
		s := b[i] - c.bias[2]
		l = l*l*l*c.gain + c.offset[0]
		n = n*n*n*c.gain + c.offset[1]
		s = s*s*s*c.gain + c.offset[2]
		r, g, u := m[0]*l+m[1]*n+m[2]*s, m[3]*l+m[4]*n+m[5]*s, m[6]*l+m[7]*n+m[8]*s
		if c.ootf != 0 {
			k := float32(min(math.Pow(float64(c.luma[0]*r+c.luma[1]*g+c.luma[2]*u), float64(c.ootf)), 1e9))
			r, g, u = r*k, g*k, u*k
		}
		x[i], y[i], b[i] = c.encode(r), c.encode(g), c.encode(u)
	}
}

func rowYCbCr(cb, y, cr []float32) {
	y, cr = y[:len(cb)], cr[:len(cb)]
	for i, u := range cb {
		l, v := y[i]+128.0/255, cr[i]
		cb[i] = l + 1.402*v
		y[i] = l - 0.114*1.772/0.587*u - 0.299*1.402/0.587*v
		cr[i] = l + 1.772*u
	}
}
