package mcprotocol_test

// PLC の実数命令が境界の値をどう扱うかを調べる実機テスト。
//
// PLC 側に docs/float-instruction-check.md のラダーが必要。
// 環境変数 PLCCMD_E2E_ADDRESS と PLCCMD_E2E_FLOATLADDER=1 を設定したときだけ実行される。
//
//	PLCCMD_E2E_ADDRESS=192.168.1.10:5000 PLCCMD_E2E_FLOATLADDER=1 go test ./mcprotocol/ -run RealPLCFloatInstructions -v
//
// 注意: D2000〜D2047 と M2000〜M2002 を使う。D は終了時に書き戻し、M は OFF に戻す。
// PLC の「演算エラー」の設定が「停止」のままだと、境界の値で CPU が STOP する。

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/terayu/plccmd/mcprotocol"
)

const (
	ladA32   = 2000 // 単精度の入力 A
	ladB32   = 2002 // 単精度の入力 B
	ladMode  = 2004 // 実行する命令
	ladA64   = 2010 // 倍精度の入力 A
	ladB64   = 2014 // 倍精度の入力 B
	ladR32   = 2020 // 単精度の結果
	ladR64   = 2030 // 倍精度の結果
	ladSD0   = 2040 // SD0 の写し
	ladReq   = 2000 // M: 実行要求
	ladDone  = 2001 // M: 実行完了
	ladReset = 2002 // M: エラー解除要求
	ladErr   = 2003 // M: SM0 の写し

	modeEAdd   = 1
	modeEDAdd  = 2
	modeEMov   = 3
	modeEDMove = 4
)

type ladderResult struct {
	err    bool
	code   uint16
	bits32 uint32
	bits64 uint64
}

type floatLadder struct {
	t *testing.T
	c mcprotocol.Client
}

func (l floatLadder) setM(n uint32, on bool) {
	l.t.Helper()
	if err := l.c.WriteBits(context.Background(), mcprotocol.DeviceM, n, []bool{on}); err != nil {
		l.t.Fatalf("M%d を書けない: %v", n, err)
	}
}

func (l floatLadder) waitM(n uint32, want bool, timeout time.Duration) bool {
	l.t.Helper()
	end := time.Now().Add(timeout)
	for {
		b, err := l.c.ReadBits(context.Background(), mcprotocol.DeviceM, n, 1)
		if err != nil {
			l.t.Fatalf("M%d を読めない: %v", n, err)
		}
		if b[0] == want {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// run は入力をビット列のまま書いて命令を 1 回実行させ、結果を返す。
func (l floatLadder) run(mode uint16, a32, b32 uint32, a64, b64 uint64) ladderResult {
	l.t.Helper()
	return l.runWith(mode, func(ctx context.Context, c mcprotocol.Client) {
		if err := mcprotocol.WriteFloat32s(ctx, c, mcprotocol.DeviceD, ladA32, []float32{math.Float32frombits(a32), math.Float32frombits(b32)}); err != nil {
			l.t.Fatal(err)
		}
		if err := mcprotocol.WriteFloat64s(ctx, c, mcprotocol.DeviceD, ladA64, []float64{math.Float64frombits(a64), math.Float64frombits(b64)}); err != nil {
			l.t.Fatal(err)
		}
	})
}

// runWith はエラーを解除してから write で入力を書き、命令を 1 回実行させて結果を返す。
func (l floatLadder) runWith(mode uint16, write func(context.Context, mcprotocol.Client)) ladderResult {
	l.t.Helper()
	ctx := context.Background()
	dev := mcprotocol.DeviceD

	l.setM(ladReq, false)
	l.setM(ladDone, false)

	l.setM(ladReset, true)
	if !l.waitM(ladErr, false, 2*time.Second) {
		code, _ := l.c.ReadWords(context.Background(), mcprotocol.DeviceD, ladSD0, 1)
		l.t.Fatalf("エラーが解除されない（M2003 が OFF にならない）。SD0=%v。停止型のエラーは SM50 では解除できないため、CPU のリセットが必要", code)
	}
	l.setM(ladReset, false)

	write(ctx, l.c)
	if err := l.c.WriteWords(ctx, dev, ladMode, []uint16{mode}); err != nil {
		l.t.Fatal(err)
	}
	// 前回の結果が残らないよう、結果欄を目印で埋めておく
	if err := l.c.WriteWords(ctx, dev, ladR32, []uint16{0xDEAD, 0xDEAD}); err != nil {
		l.t.Fatal(err)
	}
	if err := l.c.WriteWords(ctx, dev, ladR64, []uint16{0xDEAD, 0xDEAD, 0xDEAD, 0xDEAD}); err != nil {
		l.t.Fatal(err)
	}

	l.setM(ladReq, true)
	if !l.waitM(ladDone, true, 2*time.Second) {
		l.t.Fatal("M2001 が ON にならない。ラダーが入っていないか、CPU が STOP した可能性がある")
	}

	var r ladderResult
	eb, err := l.c.ReadBits(ctx, mcprotocol.DeviceM, ladErr, 1)
	if err != nil {
		l.t.Fatal(err)
	}
	r.err = eb[0]
	w, err := l.c.ReadWords(ctx, dev, ladSD0, 1)
	if err != nil {
		l.t.Fatal(err)
	}
	r.code = w[0]
	dw, err := mcprotocol.ReadDWords(ctx, l.c, dev, ladR32, 1)
	if err != nil {
		l.t.Fatal(err)
	}
	r.bits32 = dw[0]
	f64, err := mcprotocol.ReadFloat64s(ctx, l.c, dev, ladR64, 1)
	if err != nil {
		l.t.Fatal(err)
	}
	r.bits64 = math.Float64bits(f64[0])

	l.setM(ladReq, false)
	l.setM(ladDone, false)
	return r
}

func TestRealPLCFloatInstructions(t *testing.T) {
	address := os.Getenv("PLCCMD_E2E_ADDRESS")
	if address == "" || os.Getenv("PLCCMD_E2E_FLOATLADDER") != "1" {
		t.Skip("PLCCMD_E2E_ADDRESS / PLCCMD_E2E_FLOATLADDER=1 が未設定のためスキップ（docs/float-instruction-check.md 参照）")
	}
	c := realPLCConnect(t, address)
	backupD(t, c, 2000, 40) // D2040 はラダーが毎スキャン SD0 で上書きするので退避しない
	l := floatLadder{t: t, c: c}
	t.Cleanup(func() {
		for _, m := range []uint32{ladReq, ladDone, ladReset} {
			if err := c.WriteBits(context.Background(), mcprotocol.DeviceM, m, []bool{false}); err != nil {
				t.Errorf("M%d を OFF に戻せない: %v", m, err)
			}
		}
	})

	// 通常の値で、ラダーが入っていて正しく計算できることを先に確かめる
	baseline := func(when string) {
		r := l.run(modeEAdd, math.Float32bits(1.5), 0, 0, 0)
		if r.err || r.bits32 != math.Float32bits(1.5) {
			t.Fatalf("%s: 単精度 1.5+0 が正しく計算されない: err=%v code=%d 結果=%08X", when, r.err, r.code, r.bits32)
		}
		r = l.run(modeEDAdd, 0, 0, math.Float64bits(1.5), 0)
		if r.err || r.bits64 != math.Float64bits(1.5) {
			t.Fatalf("%s: 倍精度 1.5+0 が正しく計算されない: err=%v code=%d 結果=%016X", when, r.err, r.code, r.bits64)
		}
	}
	baseline("開始時")

	type tc struct {
		name string
		a32  uint32
		b32  uint32
		a64  uint64
		b64  uint64
	}
	cases := []tc{
		{"+0", 0x00000000, 0, 0x0000000000000000, 0},
		{"-0", 0x80000000, 0, 0x8000000000000000, 0},
		{"最小の正規化数", 0x00800000, 0, 0x0010000000000000, 0},
		{"最大の非正規化数", 0x007FFFFF, 0, 0x000FFFFFFFFFFFFF, 0},
		{"最小の非正規化数", 0x00000001, 0, 0x0000000000000001, 0},
		{"最大値", 0x7F7FFFFF, 0, 0x7FEFFFFFFFFFFFFF, 0},
		{"最大値+最大値（桁あふれ）", 0x7F7FFFFF, 0x7F7FFFFF, 0x7FEFFFFFFFFFFFFF, 0x7FEFFFFFFFFFFFFF},
		{"正規化数どうしで結果が非正規化数", 0x00800001, 0x80800000, 0x0010000000000001, 0x8010000000000000},
		{"+Inf", 0x7F800000, 0, 0x7FF0000000000000, 0},
		{"-Inf", 0xFF800000, 0, 0xFFF0000000000000, 0},
		{"NaN", 0x7FC00000, 0, 0x7FF8000000000000, 0},
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "\n%-44s | %-26s | %-26s | %-34s | %-34s\n", "入力", "E+ (単精度加算)", "EMOV (単精度転送)", "ED+ (倍精度加算)", "EDMOV (倍精度転送)")
	show32 := func(r ladderResult) string {
		if r.bits32 == 0xDEADDEAD {
			return fmt.Sprintf("未書込 err=%v code=%d", r.err, r.code)
		}
		return fmt.Sprintf("%08X err=%v code=%d", r.bits32, r.err, r.code)
	}
	show64 := func(r ladderResult) string {
		if r.bits64 == 0xDEADDEADDEADDEAD {
			return fmt.Sprintf("未書込 err=%v code=%d", r.err, r.code)
		}
		return fmt.Sprintf("%016X err=%v code=%d", r.bits64, r.err, r.code)
	}
	for _, k := range cases {
		eadd := l.run(modeEAdd, k.a32, k.b32, 0, 0)
		emov := l.run(modeEMov, k.a32, 0, 0, 0)
		edadd := l.run(modeEDAdd, 0, 0, k.a64, k.b64)
		edmov := l.run(modeEDMove, 0, 0, k.a64, 0)
		fmt.Fprintf(&sb, "%-44s | %-26s | %-26s | %-34s | %-34s\n", k.name, show32(eadd), show32(emov), show64(edadd), show64(edmov))
	}
	t.Log(sb.String())

	baseline("終了時")
}

// WriteFloat32sChecked / WriteFloat64sChecked で書いた値を PLC の実数命令が処理でき、
// 拒否した値は PLC に書かれないこと。
func TestRealPLCFloatChecked(t *testing.T) {
	address := os.Getenv("PLCCMD_E2E_ADDRESS")
	if address == "" || os.Getenv("PLCCMD_E2E_FLOATLADDER") != "1" {
		t.Skip("PLCCMD_E2E_ADDRESS / PLCCMD_E2E_FLOATLADDER=1 が未設定のためスキップ（docs/float-instruction-check.md 参照）")
	}
	c := realPLCConnect(t, address)
	backupD(t, c, 2000, 40) // D2040 はラダーが毎スキャン SD0 で上書きするので退避しない
	l := floatLadder{t: t, c: c}
	t.Cleanup(func() {
		for _, m := range []uint32{ladReq, ladDone, ladReset} {
			if err := c.WriteBits(context.Background(), mcprotocol.DeviceM, m, []bool{false}); err != nil {
				t.Errorf("M%d を OFF に戻せない: %v", m, err)
			}
		}
	})
	ctx := context.Background()
	dev := mcprotocol.DeviceD
	negZero32 := math.Float32frombits(0x80000000)
	negZero64 := math.Copysign(0, -1)

	checked := func(a32, b32 float32, a64, b64 float64) func(context.Context, mcprotocol.Client) {
		return func(ctx context.Context, c mcprotocol.Client) {
			if err := mcprotocol.WriteFloat32sChecked(ctx, c, dev, ladA32, []float32{a32, b32}); err != nil {
				t.Fatalf("WriteFloat32sChecked: %v", err)
			}
			if err := mcprotocol.WriteFloat64sChecked(ctx, c, dev, ladA64, []float64{a64, b64}); err != nil {
				t.Fatalf("WriteFloat64sChecked: %v", err)
			}
		}
	}

	t.Run("-0 は +0 として書かれ加算がエラーにならない", func(t *testing.T) {
		// 比較: 検査なしで -0 を書くと加算はエラーになる
		r := l.run(modeEAdd, 0x80000000, 0, 0, 0)
		t.Logf("検査なし E+(-0 + 0):  err=%v code=%d", r.err, r.code)
		if !r.err {
			t.Fatal("前提が崩れている: 検査なしの -0 で E+ がエラーにならなかった")
		}

		r = l.runWith(modeEAdd, checked(negZero32, negZero32, negZero64, negZero64))
		raw, err := c.ReadWords(ctx, dev, ladA32, 4)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("検査付き E+(-0 + -0): err=%v code=%d 結果=%08X 入力 D2000-2003=%04X", r.err, r.code, r.bits32, raw)
		if r.err || r.bits32 != 0 {
			t.Errorf("E+ が正常に処理されない: err=%v code=%d 結果=%08X", r.err, r.code, r.bits32)
		}
		if raw[1] != 0 || raw[3] != 0 {
			t.Errorf("-0 が +0 に直っていない: %04X", raw)
		}

		r = l.runWith(modeEDAdd, checked(negZero32, negZero32, negZero64, negZero64))
		raw, err = c.ReadWords(ctx, dev, ladA64, 8)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("検査付き ED+(-0 + -0): err=%v code=%d 結果=%016X 入力 D2010-2017=%04X", r.err, r.code, r.bits64, raw)
		if r.err || r.bits64 != 0 {
			t.Errorf("ED+ が正常に処理されない: err=%v code=%d 結果=%016X", r.err, r.code, r.bits64)
		}
		if raw[3] != 0 || raw[7] != 0 {
			t.Errorf("-0 が +0 に直っていない: %04X", raw)
		}
	})

	t.Run("通常の値はそのまま書かれ正しく計算される", func(t *testing.T) {
		cases := []struct {
			name   string
			a32    float32
			b32    float32
			want32 float32
			a64    float64
			b64    float64
			want64 float64
		}{
			{"1.5 + -2.25", 1.5, -2.25, -0.75, 1.5, -2.25, -0.75},
			{"最大値 + 負の最大値", math.MaxFloat32, -math.MaxFloat32, 0, math.MaxFloat64, -math.MaxFloat64, 0},
			{"最小の正規化数 + 0", math.Float32frombits(0x00800000), 0, math.Float32frombits(0x00800000),
				math.Float64frombits(0x0010000000000000), 0, math.Float64frombits(0x0010000000000000)},
		}
		for _, k := range cases {
			r := l.runWith(modeEAdd, checked(k.a32, k.b32, 0, 0))
			if r.err || r.bits32 != math.Float32bits(k.want32) {
				t.Errorf("E+ %s: err=%v code=%d 結果=%08X want %08X", k.name, r.err, r.code, r.bits32, math.Float32bits(k.want32))
			}
			r = l.runWith(modeEDAdd, checked(0, 0, k.a64, k.b64))
			if r.err || r.bits64 != math.Float64bits(k.want64) {
				t.Errorf("ED+ %s: err=%v code=%d 結果=%016X want %016X", k.name, r.err, r.code, r.bits64, math.Float64bits(k.want64))
			}
		}
	})

	t.Run("拒否した値は PLC に書かれない", func(t *testing.T) {
		marker := make([]uint16, 18) // D2000〜D2017
		for i := range marker {
			marker[i] = 0xA500 + uint16(i)
		}
		if err := c.WriteWords(ctx, dev, ladA32, marker); err != nil {
			t.Fatal(err)
		}
		bad32 := map[string]float32{
			"NaN": float32(math.NaN()), "+Inf": float32(math.Inf(1)), "-Inf": float32(math.Inf(-1)),
			"denormal": math.Float32frombits(0x00000001),
		}
		bad64 := map[string]float64{
			"NaN": math.NaN(), "+Inf": math.Inf(1), "-Inf": math.Inf(-1),
			"denormal": math.Float64frombits(0x0000000000000001),
		}
		var ife *mcprotocol.InvalidFloatError
		for kind, v := range bad32 {
			err := mcprotocol.WriteFloat32sChecked(ctx, c, dev, ladA32, []float32{1, v})
			if !errors.As(err, &ife) || ife.Kind != kind || ife.Index != 1 {
				t.Errorf("float32 %s: got %v", kind, err)
			}
		}
		for kind, v := range bad64 {
			err := mcprotocol.WriteFloat64sChecked(ctx, c, dev, ladA64, []float64{1, v})
			if !errors.As(err, &ife) || ife.Kind != kind || ife.Index != 1 {
				t.Errorf("float64 %s: got %v", kind, err)
			}
		}
		got, err := c.ReadWords(ctx, dev, ladA32, 18)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, marker) {
			t.Errorf("拒否したのに PLC の値が変わった\ngot  %04X\nwant %04X", got, marker)
		}
		eb, err := c.ReadBits(ctx, mcprotocol.DeviceM, ladErr, 1)
		if err != nil {
			t.Fatal(err)
		}
		if eb[0] {
			t.Error("PLC でエラーが検出されている（M2003 が ON）")
		}
	})
}
