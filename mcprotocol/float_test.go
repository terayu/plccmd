package mcprotocol

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
)

// WriteFloat32s / WriteFloat64s の要求フレームが期待どおりのバイト列になること
func TestWriteFloatsRequestFrame(t *testing.T) {
	tests := []struct {
		name  string
		write func(Client) error
		body  []byte // 点数以降
		n     byte   // 要求データ長
	}{
		{
			name:  "float32",
			write: func(c Client) error { return WriteFloat32s(ctx, c, DeviceD, 100, []float32{1.0}) },
			n:     0x10,
			body: []byte{
				0x02, 0x00, // 点数 2
				0x00, 0x00, 0x80, 0x3F, // 0x3F800000 下位ワード先
			},
		},
		{
			name:  "float64",
			write: func(c Client) error { return WriteFloat64s(ctx, c, DeviceD, 100, []float64{1.0}) },
			n:     0x14,
			body: []byte{
				0x04, 0x00, // 点数 4
				0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xF0, 0x3F, // 0x3FF0000000000000 最下位ワード先
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plc := newRecordingPLC(t, okResponse)
			c, err := NewUDPClient(context.Background(), DefaultConfig(plc.addr))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()

			if err := tt.write(c); err != nil {
				t.Fatal(err)
			}
			want := append([]byte{
				0x50, 0x00, 0x00, 0xFF, 0xFF, 0x03, 0x00, // ヘッダ
				tt.n, 0x00, // 要求データ長
				0x10, 0x00, // 監視タイマ
				0x01, 0x14, // コマンド 0x1401
				0x00, 0x00, // サブコマンド (ワード)
				0x64, 0x00, 0x00, // 先頭デバイス番号 100
				0xA8, // デバイスコード D
			}, tt.body...)
			if got := plc.request(t); !bytes.Equal(got, want) {
				t.Fatalf("フレーム不一致\ngot  % 02X\nwant % 02X", got, want)
			}
		})
	}
}

// ReadFloat64s が応答を最下位ワード先で組み立て、点数の 4 倍を要求すること
func TestReadFloat64sResponse(t *testing.T) {
	resp := []byte{0xD0, 0x00, 0x00, 0xFF, 0xFF, 0x03, 0x00, 0x12, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xF0, 0x3F, // 1.0
		0x18, 0x2D, 0x44, 0x54, 0xFB, 0x21, 0x09, 0xC0} // -π
	plc := newRecordingPLC(t, resp)
	c := newClient(t, plc.addr)

	got, err := ReadFloat64s(ctx, c, DeviceD, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []float64{1.0, -math.Pi}; !reflect.DeepEqual(got, want) {
		t.Fatalf("値が不正: got %v want %v", got, want)
	}
	req := plc.request(t)
	if n := uint16(req[19]) | uint16(req[20])<<8; n != 8 {
		t.Fatalf("要求点数が不正: got %d want 8", n)
	}
}

// ワードの並び（下位が先）
func TestFloatsWordOrder(t *testing.T) {
	m := newMemClient()
	if err := WriteFloat32s(ctx, m, DeviceD, 0, []float32{-1.5}); err != nil { // 0xBFC00000
		t.Fatal(err)
	}
	if m.words[0] != 0x0000 || m.words[1] != 0xBFC0 {
		t.Fatalf("float32 のワード順が不正: D0=%#04x D1=%#04x", m.words[0], m.words[1])
	}

	if err := WriteFloat64s(ctx, m, DeviceD, 10, []float64{math.Pi}); err != nil { // 0x400921FB54442D18
		t.Fatal(err)
	}
	want := []uint16{0x2D18, 0x5444, 0x21FB, 0x4009}
	for i, w := range want {
		if got := m.words[10+uint32(i)]; got != w {
			t.Fatalf("float64 のワード順が不正: D%d=%#04x want %#04x", 10+i, got, w)
		}
	}
}

// 書いて読み戻すとビット列まで一致し、呼び出しは各 1 回であること
func TestFloatsRoundTrip(t *testing.T) {
	t.Run("float32", func(t *testing.T) {
		m := newMemClient()
		in := []float32{0, float32(math.Copysign(0, -1)), 1, -1.5, math.MaxFloat32, math.SmallestNonzeroFloat32,
			float32(math.Inf(1)), float32(math.Inf(-1)), float32(math.NaN())}
		if err := WriteFloat32s(ctx, m, DeviceD, 0, in); err != nil {
			t.Fatal(err)
		}
		got, err := ReadFloat32s(ctx, m, DeviceD, 0, uint16(len(in)))
		if err != nil {
			t.Fatal(err)
		}
		for i := range in {
			if math.Float32bits(got[i]) != math.Float32bits(in[i]) {
				t.Errorf("[%d] got %v want %v", i, got[i], in[i])
			}
		}
		if want := []uint16{18, 18}; !reflect.DeepEqual(m.points, want) {
			t.Fatalf("呼び出し点数が不正: got %v want %v", m.points, want)
		}
	})
	t.Run("float64", func(t *testing.T) {
		m := newMemClient()
		in := []float64{0, math.Copysign(0, -1), 1, -math.Pi, math.MaxFloat64, math.SmallestNonzeroFloat64,
			math.Inf(1), math.Inf(-1), math.NaN()}
		if err := WriteFloat64s(ctx, m, DeviceD, 0, in); err != nil {
			t.Fatal(err)
		}
		got, err := ReadFloat64s(ctx, m, DeviceD, 0, uint16(len(in)))
		if err != nil {
			t.Fatal(err)
		}
		for i := range in {
			if math.Float64bits(got[i]) != math.Float64bits(in[i]) {
				t.Errorf("[%d] got %v want %v", i, got[i], in[i])
			}
		}
		if want := []uint16{36, 36}; !reflect.DeepEqual(m.points, want) {
			t.Fatalf("呼び出し点数が不正: got %v want %v", m.points, want)
		}
	})
}

// 点数の範囲外は通信前にエラーになり、上限ちょうどは通ること
func TestFloatsValidation(t *testing.T) {
	m := newMemClient()
	for _, n := range []uint16{0, 481, 32768} {
		if _, err := ReadFloat32s(ctx, m, DeviceD, 0, n); err == nil {
			t.Errorf("ReadFloat32s %d 点がエラーにならなかった", n)
		}
	}
	for _, n := range []int{0, 481} {
		if err := WriteFloat32s(ctx, m, DeviceD, 0, make([]float32, n)); err == nil {
			t.Errorf("WriteFloat32s %d 要素がエラーにならなかった", n)
		}
	}
	for _, n := range []uint16{0, 241, 16384} {
		if _, err := ReadFloat64s(ctx, m, DeviceD, 0, n); err == nil {
			t.Errorf("ReadFloat64s %d 点がエラーにならなかった", n)
		}
	}
	for _, n := range []int{0, 241, 16385} {
		if err := WriteFloat64s(ctx, m, DeviceD, 0, make([]float64, n)); err == nil {
			t.Errorf("WriteFloat64s %d 要素がエラーにならなかった", n)
		}
	}
	if len(m.points) != 0 {
		t.Fatalf("エラーなのに呼び出しが記録された: %v", m.points)
	}

	if _, err := ReadFloat32s(ctx, m, DeviceD, 0, 480); err != nil {
		t.Fatalf("float32 480 点が失敗した: %v", err)
	}
	if _, err := ReadFloat64s(ctx, m, DeviceD, 0, 240); err != nil {
		t.Fatalf("float64 240 点が失敗した: %v", err)
	}
	if want := []uint16{960, 960}; !reflect.DeepEqual(m.points, want) {
		t.Fatalf("ReadWords に渡った点数が不正: got %v want %v", m.points, want)
	}
}

// PLC のエラーが包まれずに取り出せること
func TestFloatsErrorPropagation(t *testing.T) {
	m := newMemClient()
	m.err = &EndCodeError{Code: 0xC051}

	_, r32 := ReadFloat32s(ctx, m, DeviceD, 0, 1)
	w32 := WriteFloat32s(ctx, m, DeviceD, 0, []float32{1})
	_, r64 := ReadFloat64s(ctx, m, DeviceD, 0, 1)
	w64 := WriteFloat64s(ctx, m, DeviceD, 0, []float64{1})
	for name, err := range map[string]error{"Read32": r32, "Write32": w32, "Read64": r64, "Write64": w64} {
		var ece *EndCodeError
		if !errors.As(err, &ece) || ece.Code != 0xC051 {
			t.Errorf("%s: EndCodeError を取り出せない: %v", name, err)
		}
	}
}

// 要求より短い結果が返っても panic せずエラーになること
func TestReadFloatsShortResponse(t *testing.T) {
	m := newMemClient()
	m.short = true

	if _, err := ReadFloat32s(ctx, m, DeviceD, 0, 2); err == nil {
		t.Fatal("float32: 語数不足がエラーにならなかった")
	}
	if _, err := ReadFloat64s(ctx, m, DeviceD, 0, 2); err == nil {
		t.Fatal("float64: 語数不足がエラーにならなかった")
	}
}

// Checked: -0 は +0 に直して書き、通常の値はそのまま書くこと。呼び出し側の slice は変えないこと
func TestWriteFloatsCheckedNormalizesNegativeZero(t *testing.T) {
	m := newMemClient()
	in32 := []float32{float32(math.Copysign(0, -1)), -1.5, math.MaxFloat32, math.Float32frombits(0x00800000)}
	if err := WriteFloat32sChecked(ctx, m, DeviceD, 0, in32); err != nil {
		t.Fatal(err)
	}
	got32, _ := ReadFloat32s(ctx, m, DeviceD, 0, uint16(len(in32)))
	want32 := []uint32{0, 0xBFC00000, 0x7F7FFFFF, 0x00800000}
	for i, w := range want32 {
		if g := math.Float32bits(got32[i]); g != w {
			t.Errorf("float32[%d]: got %08X want %08X", i, g, w)
		}
	}
	if math.Float32bits(in32[0]) != 0x80000000 {
		t.Error("呼び出し側の slice が書き換えられた")
	}

	in64 := []float64{math.Copysign(0, -1), -math.Pi, math.MaxFloat64, math.Float64frombits(0x0010000000000000)}
	if err := WriteFloat64sChecked(ctx, m, DeviceD, 100, in64); err != nil {
		t.Fatal(err)
	}
	got64, _ := ReadFloat64s(ctx, m, DeviceD, 100, uint16(len(in64)))
	want64 := []uint64{0, math.Float64bits(-math.Pi), 0x7FEFFFFFFFFFFFFF, 0x0010000000000000}
	for i, w := range want64 {
		if g := math.Float64bits(got64[i]); g != w {
			t.Errorf("float64[%d]: got %016X want %016X", i, g, w)
		}
	}
	if math.Float64bits(in64[0]) != 1<<63 {
		t.Error("呼び出し側の slice が書き換えられた")
	}
}

// Checked: 拒否する値があれば *InvalidFloatError を返し、通信しないこと
func TestWriteFloatsCheckedRejects(t *testing.T) {
	cases32 := []struct {
		bits uint32
		kind string
	}{
		{0x7FC00000, "NaN"}, {0xFFFFFFFF, "NaN"}, {0x7F800001, "NaN"},
		{0x7F800000, "+Inf"}, {0xFF800000, "-Inf"},
		{0x00000001, "denormal"}, {0x007FFFFF, "denormal"}, {0x80000001, "denormal"},
	}
	for _, tc := range cases32 {
		m := newMemClient()
		err := WriteFloat32sChecked(ctx, m, DeviceD, 0, []float32{1, math.Float32frombits(tc.bits)})
		var ife *InvalidFloatError
		if !errors.As(err, &ife) || ife.Index != 1 || ife.Kind != tc.kind {
			t.Errorf("float32 %08X: got %v want Index=1 Kind=%s", tc.bits, err, tc.kind)
		}
		if len(m.points) != 0 {
			t.Errorf("float32 %08X: 拒否したのに通信した", tc.bits)
		}
	}

	cases64 := []struct {
		bits uint64
		kind string
	}{
		{0x7FF8000000000000, "NaN"}, {0xFFFFFFFFFFFFFFFF, "NaN"}, {0x7FF0000000000001, "NaN"},
		{0x7FF0000000000000, "+Inf"}, {0xFFF0000000000000, "-Inf"},
		{0x0000000000000001, "denormal"}, {0x000FFFFFFFFFFFFF, "denormal"}, {0x8000000000000001, "denormal"},
	}
	for _, tc := range cases64 {
		m := newMemClient()
		err := WriteFloat64sChecked(ctx, m, DeviceD, 0, []float64{1, math.Float64frombits(tc.bits)})
		var ife *InvalidFloatError
		if !errors.As(err, &ife) || ife.Index != 1 || ife.Kind != tc.kind {
			t.Errorf("float64 %016X: got %v want Index=1 Kind=%s", tc.bits, err, tc.kind)
		}
		if len(m.points) != 0 {
			t.Errorf("float64 %016X: 拒否したのに通信した", tc.bits)
		}
	}
}

// Checked: 点数の検査と PLC エラーの伝わり方は通常版と同じであること
func TestWriteFloatsCheckedPassThrough(t *testing.T) {
	m := newMemClient()
	if err := WriteFloat32sChecked(ctx, m, DeviceD, 0, nil); err == nil {
		t.Error("float32 0 要素がエラーにならなかった")
	}
	if err := WriteFloat64sChecked(ctx, m, DeviceD, 0, make([]float64, 241)); err == nil {
		t.Error("float64 241 要素がエラーにならなかった")
	}
	m.err = &EndCodeError{Code: 0xC051}
	var ece *EndCodeError
	if err := WriteFloat32sChecked(ctx, m, DeviceD, 0, []float32{1}); !errors.As(err, &ece) {
		t.Errorf("float32: EndCodeError を取り出せない: %v", err)
	}
	if err := WriteFloat64sChecked(ctx, m, DeviceD, 0, []float64{1}); !errors.As(err, &ece) {
		t.Errorf("float64: EndCodeError を取り出せない: %v", err)
	}
}
