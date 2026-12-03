package F

import (
	"bytes"
	"testing"
)

// 143.9 ns/op            16 B/op          1 allocs/op
func Benchmark(b *testing.B) {
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Btoi([]byte{1, 2, 3, 4, 5, 5}, 0, 4)
	}
}

func TestItob32(t *testing.T) {
	t.Log(Btoi([]byte{1, 2, 3, 4, 5}, 0, 4))
	t.Log(Btoiv2([]byte{1, 2, 3, 4, 5}, 0, 4))
	t.Log(Btoi16v2([]byte{1, 2}, 0))
	// t.Log(Btoi16([]byte{1, 2}, 0))
}

func Test1(t *testing.T) {
	// if Btoi([]byte{1, 2, 3, 4, 5}, 0, 4) != int64(Btoi32([]byte{1, 2, 3, 4, 5}, 0)) {
	// 	t.Fatal()
	// }
	if !bytes.Equal(Itob64(Btoi([]byte{0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, 0, 8)), []byte{0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}) {
		t.Fatal()
	}
}

// 输入短于请求长度时，按“左侧补0”解释（数据右侧不足则视为低位0）。
func TestBtoiv2ShortInput(t *testing.T) {
	if got := Btoiv2([]byte{0x01, 0x02}, 0, 8); got != 0x0102 {
		t.Errorf("Btoiv2([0x01,0x02], 0, 8) = %#x; want 0x102", got)
	}
}

// offset 大于 len(b) 时应返回 0，不应 panic。
// 调用方（如 Reply/decoder/fmp4Decode.go 的 searchBox）用不可信的长度字段计算偏移，
// 截断/畸形数据可能让 offset 越界。
func TestBtoi_OffsetOutOfRange(t *testing.T) {
	b := []byte{0x01, 0x02, 0x03}
	cases := []struct {
		name string
		call func() int64
	}{
		{"Btoiv2", func() int64 { return Btoiv2(b, 4, 4) }},
		{"Btoi", func() int64 { return Btoi(b, 4, 4) }},
		{"Btoi64v2", func() int64 { return Btoi64v2(b, 4) }},
		{"Btoui32v2", func() int64 { return int64(Btoui32v2(b, 4)) }},
		{"Btoi32v2", func() int64 { return int64(Btoi32v2(b, 4)) }},
		{"Btoi16v2", func() int64 { return int64(Btoi16v2(b, 4)) }},
		{"Btoui32", func() int64 { return int64(Btoui32(b, 4)) }},
		{"Btoui16", func() int64 { return int64(Btoui16(b, 4)) }},
		{"Btoi64", func() int64 { return Btoi64(b, 4) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s(offset=4) panic: %v（期望返回0）", c.name, r)
				}
			}()
			if got := c.call(); got != 0 {
				t.Errorf("%s(offset=4) = %#x; want 0", c.name, got)
			}
		})
	}
}

// TestBtoi_NegativeOffset 证明 F/B_I.go 字节读取函数的缺陷：
// 各函数只检查了上界 offset > len(b)，没有检查下界 offset < 0，
// 于是 b[offset:...]（v2 系列）或 b[offset+i]（旧实现）会触发
// “slice bounds out of range”/“index out of range” panic，
// 而上传入 offset 越界（offset > len(b)）时它们会安全返回 0。
//
// 调用方 Reply/decoder/fmp4Decode.go 的 searchBox 用不可信长度推导偏移：
//
//	*cu += nextBoxIndex - fmp4BoxLenSize
//	e = i + int(F.Btoiv2(buf, *cu, fmp4BoxLenSize))
//
// 畸形/截断的 fmp4 流可使 *cu 为负，长驻的录制进程会因此整个 panic，
// 而不是按约定返回 0 / io.EOF。
//
// 该用例在当前实现上会失败（panic），即证明了 bug。
func TestBtoi_NegativeOffset(t *testing.T) {
	b := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	cases := []struct {
		name string
		call func() int64
	}{
		{"Btoiv2", func() int64 { return Btoiv2(b, -1, 4) }},
		{"Btoi", func() int64 { return Btoi(b, -1, 4) }},
		{"Btoi64v2", func() int64 { return Btoi64v2(b, -1) }},
		{"Btoui32v2", func() int64 { return int64(Btoui32v2(b, -1)) }},
		{"Btoi32v2", func() int64 { return int64(Btoi32v2(b, -1)) }},
		{"Btoi16v2", func() int64 { return int64(Btoi16v2(b, -1)) }},
		{"Btoui32", func() int64 { return int64(Btoui32(b, -1)) }},
		{"Btoui16", func() int64 { return int64(Btoui16(b, -1)) }},
		{"Btoi64", func() int64 { return Btoi64(b, -1) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s(offset=-1) panic: %v（期望返回0）", c.name, r)
				}
			}()
			if got := c.call(); got != 0 {
				t.Errorf("%s(offset=-1) = %#x; want 0", c.name, got)
			}
		})
	}
}

// 回归：offset 非 0 且窗口被截断时，仍应按“左侧补0”解释。
// 修复前 Btoiv2 会把剩余字节右对齐到 size 窗口（返回 0xbbcc0000），
// 与 Btoui32v2 的左侧补 0 语义不一致。
func TestBtoiv2ShortInputWithOffset(t *testing.T) {
	b := []byte{0xAA, 0xBB, 0xCC}
	// 从 offset=1 起仅剩 2 字节，size=4 → 0x0000bbcc
	if got, want := Btoiv2(b, 1, 4), int64(0xbbcc); got != want {
		t.Errorf("Btoiv2(b, 1, 4) = %#x; want %#x", got, want)
	}
	// size=2 时窗口恰好完整，应原样解析
	if got, want := Btoiv2(b, 1, 2), int64(0xbbcc); got != want {
		t.Errorf("Btoiv2(b, 1, 2) = %#x; want %#x", got, want)
	}
	// 与其它长度读取函数读取同一窗口的结果保持一致
	if got, want := Btoiv2(b, 1, 4), int64(Btoui32v2(b[1:], 0)); got != want {
		t.Errorf("Btoiv2(b, 1, 4) = %#x; Btoui32v2(b[1:], 0) = %#x", got, want)
	}
	if got, want := Btoi64v2(b, 1), int64(0xbbcc); got != want {
		t.Errorf("Btoi64v2(b, 1) = %#x; want %#x", got, want)
	}
	if got, want := Btoi(b, 1, 8), int64(0xbbcc); got != want {
		t.Errorf("Btoi(b, 1, 8) = %#x; want %#x", got, want)
	}
}

// 边界：offset == len(b) 等价于读取空窗口，所有读取函数都应返回 0，
// 且不得 panic（修复前 *v2 系列会因 b[offset:] 有效但后续长度计算错误而异常）。
func TestBtoi_OffsetEqualsLen(t *testing.T) {
	b := []byte{0x01, 0x02, 0x03}
	cases := []struct {
		name string
		call func() int64
	}{
		{"Btoiv2", func() int64 { return Btoiv2(b, len(b), 4) }},
		{"Btoi", func() int64 { return Btoi(b, len(b), 4) }},
		{"Btoi64v2", func() int64 { return Btoi64v2(b, len(b)) }},
		{"Btoui32v2", func() int64 { return int64(Btoui32v2(b, len(b))) }},
		{"Btoi32v2", func() int64 { return int64(Btoi32v2(b, len(b))) }},
		{"Btoi16v2", func() int64 { return int64(Btoi16v2(b, len(b))) }},
		{"Btoui32", func() int64 { return int64(Btoui32(b, len(b))) }},
		{"Btoui16", func() int64 { return int64(Btoui16(b, len(b))) }},
		{"Btoi64", func() int64 { return Btoi64(b, len(b)) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s(offset=len(b)) panic: %v（期望返回0）", c.name, r)
				}
			}()
			if got := c.call(); got != 0 {
				t.Errorf("%s(offset=len(b)) = %#x; want 0", c.name, got)
			}
		})
	}
}
