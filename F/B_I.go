package F

/*
整数 字节转换区
64 8字节
32 4字节
16 2字节
*/
func Itob64(v int64) []byte {
	//binary.BigEndian.PutUint64
	b := make([]byte, 8)
	b[0] = byte(v >> 56)
	b[1] = byte(v >> 48)
	b[2] = byte(v >> 40)
	b[3] = byte(v >> 32)
	b[4] = byte(v >> 24)
	b[5] = byte(v >> 16)
	b[6] = byte(v >> 8)
	b[7] = byte(v)
	return b
}

func Itob32(v int32) []byte {
	//binary.BigEndian.PutUint32
	b := make([]byte, 4)
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
	return b
}

func Itob16(v int16) []byte {
	//binary.BigEndian.PutUint16
	b := make([]byte, 2)
	b[0] = byte(v >> 8)
	b[1] = byte(v)
	return b
}

// Depercated: use Btoiv2
func Btoi(b []byte, offset int, size int) int64 {
	return Btoiv2(b, offset, size)
}

func Btoiv2(b []byte, offset int, size int) (r int64) {
	if size > 8 || size < 0 {
		panic("wrong size")
	}
	if offset > len(b) || offset < 0 {
		return 0
	}
	b = b[offset:min(offset+8, len(b))]
	shift := 8 - min(size, len(b)) + 1
	//binary.BigEndian.Uint64
	for i := 8; i >= shift; i-- {
		if len(b) >= i {
			r |= int64(b[len(b)-i]) << (8 * (i - shift))
		} else {
			shift -= 1
		}
	}
	return r
}

// Depercated: use Btoui32v2
func Btoui32(b []byte, offset int) uint32 {
	return Btoui32v2(b, offset)
}

// 当len(b)<4时， 将在左侧补0; >4时，从左向右读4位后面忽略
func Btoui32v2(b []byte, offset int) (r uint32) {
	if offset > len(b) || offset < 0 {
		return 0
	}
	b = b[offset:min(offset+4, len(b))]
	//binary.BigEndian.Uint32
	for i := 4; i > 0; i-- {
		if len(b) >= i {
			r |= uint32(b[len(b)-i]) << (8 * (i - 1))
		}
	}
	return r
}

// uses Btoi32v2
// func Btoi32(b []byte, offset int) (r int32) {
// 	s := 4
// 	bu := make([]byte, s)
// 	l := len(b) - offset
// 	if l > s {
// 		l = s
// 	}
// 	for i := 0; i < s && i < l; i++ {
// 		bu[i+s-l] = b[offset+i]
// 	}

// 	//binary.BigEndian.Uint32
// 	return int32((uint32(bu[3]) | uint32(bu[2])<<8 | uint32(bu[1])<<16 | uint32(bu[0])<<24))
// }

// 当len(b)<4时， 将在左侧补0; >4时，从左向右读4位后面忽略
func Btoi32v2(b []byte, offset int) (r int32) {
	if offset > len(b) || offset < 0 {
		return 0
	}
	b = b[offset:min(offset+4, len(b))]
	//binary.BigEndian.Uint32
	for i := 4; i > 0; i-- {
		if len(b) >= i {
			r |= int32(b[len(b)-i]) << (8 * (i - 1))
		}
	}
	return r
}

func Btoui16(b []byte, offset int) (r uint16) {
	if offset > len(b) || offset < 0 {
		return 0
	}
	b = b[offset:min(offset+2, len(b))]
	for i := 2; i > 0; i-- {
		if len(b) >= i {
			r |= uint16(b[len(b)-i]) << (8 * (i - 1))
		}
	}
	return r
}

// 当len(b)<2时， 将在左侧补0; >2时，从左向右读4位后面忽略
func Btoi16v2(b []byte, offset int) (r int16) {
	if offset > len(b) || offset < 0 {
		return 0
	}
	b = b[offset:min(offset+2, len(b))]
	//binary.BigEndian.Uint32
	for i := 2; i > 0; i-- {
		if len(b) >= i {
			r |= int16(b[len(b)-i]) << (8 * (i - 1))
		}
	}
	return r
}

// use Btoi16v2
// func Btoi16(b []byte, offset int) int16 {
// 	s := 2
// 	bu := make([]byte, s)
// 	l := len(b) - offset
// 	if l > s {
// 		l = s
// 	}
// 	for i := 0; i < s && i < l; i++ {
// 		bu[i+s-l] = b[offset+i]
// 	}

// 	//binary.BigEndian.Uint16
// 	return int16(uint16(bu[1]) | uint16(bu[0])<<8)
// }

// Depercated: use Btoi64v2
func Btoi64(b []byte, offset int) int64 {
	return Btoi64v2(b, offset)
}

func Btoi64v2(b []byte, offset int) int64 {
	return Btoiv2(b, offset, 8)
}
