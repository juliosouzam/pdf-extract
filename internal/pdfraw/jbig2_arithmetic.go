package pdfraw

// The probability states and decoder use ITU-T T.88 Annex E.
type jbigProbability struct {
	qe           uint32
	nextMPS      uint8
	nextLPS      uint8
	switchSymbol bool
}

var _jbigProbability = [...]jbigProbability{
	{0x5601, 1, 1, true}, {0x3401, 2, 6, false}, {0x1801, 3, 9, false},
	{0x0ac1, 4, 12, false}, {0x0521, 5, 29, false}, {0x0221, 38, 33, false},
	{0x5601, 7, 6, true}, {0x5401, 8, 14, false}, {0x4801, 9, 14, false},
	{0x3801, 10, 14, false}, {0x3001, 11, 17, false}, {0x2401, 12, 18, false},
	{0x1c01, 13, 20, false}, {0x1601, 29, 21, false}, {0x5601, 15, 14, true},
	{0x5401, 16, 14, false}, {0x5101, 17, 15, false}, {0x4801, 18, 16, false},
	{0x3801, 19, 17, false}, {0x3401, 20, 18, false}, {0x3001, 21, 19, false},
	{0x2801, 22, 19, false}, {0x2401, 23, 20, false}, {0x2201, 24, 21, false},
	{0x1c01, 25, 22, false}, {0x1801, 26, 23, false}, {0x1601, 27, 24, false},
	{0x1401, 28, 25, false}, {0x1201, 29, 26, false}, {0x1101, 30, 27, false},
	{0x0ac1, 31, 28, false}, {0x09c1, 32, 29, false}, {0x08a1, 33, 30, false},
	{0x0521, 34, 31, false}, {0x0441, 35, 32, false}, {0x02a1, 36, 33, false},
	{0x0221, 37, 34, false}, {0x0141, 38, 35, false}, {0x0111, 39, 36, false},
	{0x0085, 40, 37, false}, {0x0049, 41, 38, false}, {0x0025, 42, 39, false},
	{0x0015, 43, 40, false}, {0x0009, 44, 41, false}, {0x0005, 45, 42, false},
	{0x0001, 45, 43, false}, {0x5601, 46, 46, false},
}

type jbigContext struct{ state, mostLikely uint8 }

type jbigArithmetic struct {
	data           []byte
	position       int
	bits           int
	interval, code uint32
}

func newJBIGArithmetic(data []byte) jbigArithmetic {
	decoder := jbigArithmetic{data: data, interval: 0x8000, code: uint32(data[0]) << 16}
	decoder.byteIn()
	decoder.code <<= 7
	decoder.bits -= 7
	return decoder
}

func (d *jbigArithmetic) byteIn() {
	current, next := d.data[d.position], d.data[d.position+1]
	d.bits = 8
	switch {
	case current == 0xff && next > 0x8f:
		// At the terminating marker the remaining bits are all ones.
		d.code += 0xff00
	case current == 0xff:
		d.position++
		d.code += uint32(next) << 9
		d.bits = 7
	default:
		d.position++
		d.code += uint32(next) << 8
	}
}

func (d *jbigArithmetic) read(ctx *jbigContext) uint8 {
	state := _jbigProbability[ctx.state]
	bit := ctx.mostLikely
	d.interval -= state.qe
	if d.code>>16 < state.qe {
		if d.interval >= state.qe {
			bit ^= 1
		}
		d.interval = state.qe
	} else {
		d.code -= state.qe << 16
		if d.interval >= 0x8000 {
			return bit
		}
		if d.interval < state.qe {
			bit ^= 1
		}
	}
	if bit == ctx.mostLikely {
		ctx.state = state.nextMPS
	} else {
		ctx.state = state.nextLPS
		if state.switchSymbol {
			ctx.mostLikely ^= 1
		}
	}
	for d.interval < 0x8000 {
		if d.bits == 0 {
			d.byteIn()
		}
		d.interval <<= 1
		d.code <<= 1
		d.bits--
	}
	return bit
}
