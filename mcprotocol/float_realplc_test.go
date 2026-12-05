package mcprotocol_test

// 実数読み書きの実機テスト。
//
// 環境変数 PLCCMD_E2E_ADDRESS と PLCCMD_E2E_FLOATD を両方設定したときだけ実行される。
//
//	PLCCMD_E2E_ADDRESS=192.168.1.10:5000 PLCCMD_E2E_FLOATD=5000 go test ./mcprotocol/ -run RealPLC -v
//
// 注意: TestRealPLCFloats は D(floatd)〜D(floatd+17) の 18 ワードを、
// TestRealPLCFloatBoundaries は D(floatd)〜D(floatd+959) の 960 ワードを一時的に上書きする。
// テスト前の値を読み出しておき、終了時に書き戻す。稼働中の設備には向けないこと。
//
// D の最終番号をまたぐ読み書きのテストは、PLCCMD_E2E_DLAST（D の最終番号）を設定したときだけ実行される。
// D(dlast-7)〜D(dlast) を一時的に上書きし、終了時に書き戻す。
//
//	PLCCMD_E2E_ADDRESS=192.168.1.10:5000 PLCCMD_E2E_DLAST=12287 go test ./mcprotocol/ -run RealPLCFloatDeviceEnd -v
//
// 接続は UDP、ルート情報は自局アクセス (mcprotocol.DefaultConfig) を前提とする。

import (
	"context"
	"errors"
	"math"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/terayu/plccmd/mcprotocol"
)

// realPLCFloatSetup は実機に接続し、D(head)〜D(head+total-1) を退避して、
// テスト終了時に書き戻して確認するよう登録する。
func realPLCFloatSetup(t *testing.T, total uint16) (mcprotocol.Client, uint32) {
	t.Helper()
	address := os.Getenv("PLCCMD_E2E_ADDRESS")
	headEnv := os.Getenv("PLCCMD_E2E_FLOATD")
	if address == "" || headEnv == "" {
		t.Skip("PLCCMD_E2E_ADDRESS / PLCCMD_E2E_FLOATD が未設定のためスキップ")
	}
	n, err := strconv.ParseUint(headEnv, 0, 32)
	if err != nil {
		t.Fatalf("PLCCMD_E2E_FLOATD の値が不正: %v", err)
	}
	head := uint32(n)
	c := realPLCConnect(t, address)
	backupD(t, c, head, total)
	return c, head
}

// realPLCConnect は実機に UDP で接続し、テスト終了時に閉じるよう登録する。
// backupD より先に呼ぶこと（Cleanup は登録の逆順に実行されるので、書き戻しの後に閉じる）。
func realPLCConnect(t *testing.T, address string) mcprotocol.Client {
	t.Helper()
	c, err := mcprotocol.NewUDPClient(context.Background(), mcprotocol.DefaultConfig(address))
	if err != nil {
		t.Fatalf("PLC に接続できない (%s): %v", address, err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// backupD は D(head)〜D(head+total-1) を退避し、テスト終了時に書き戻して確認するよう登録する。
func backupD(t *testing.T, c mcprotocol.Client, head uint32, total uint16) {
	t.Helper()
	orig, err := c.ReadWords(context.Background(), mcprotocol.DeviceD, head, total)
	if err != nil {
		t.Fatalf("元の値を読めない: %v", err)
	}
	t.Logf("D%d〜D%d (%d 語) を退避", head, head+uint32(total)-1, total)
	t.Cleanup(func() {
		if err := c.WriteWords(context.Background(), mcprotocol.DeviceD, head, orig); err != nil {
			t.Errorf("元の値を書き戻せない（手動で復旧が必要）: %v  値=%04X", err, orig)
			return
		}
		back, err := c.ReadWords(context.Background(), mcprotocol.DeviceD, head, total)
		if err != nil || !reflect.DeepEqual(back, orig) {
			t.Errorf("書き戻しの確認に失敗: got %04X err=%v", back, err)
			return
		}
		t.Logf("D%d〜D%d を元の値に戻した", head, head+uint32(total)-1)
	})
}

func TestRealPLCFloats(t *testing.T) {
	const total = 18 // float32 3 点 (6 語) + float64 3 点 (12 語)
	c, head := realPLCFloatSetup(t, total)
	ctx := context.Background()

	f32 := []float32{1.0, -1.5, 3.1415927}
	f64 := []float64{1.0, -math.Pi, 1e300}
	h64 := head + 6

	if err := mcprotocol.WriteFloat32s(ctx, c, mcprotocol.DeviceD, head, f32); err != nil {
		t.Fatalf("WriteFloat32s: %v", err)
	}
	if err := mcprotocol.WriteFloat64s(ctx, c, mcprotocol.DeviceD, h64, f64); err != nil {
		t.Fatalf("WriteFloat64s: %v", err)
	}

	// PLC 上のワード配置が下位ワード先になっていること
	raw, err := c.ReadWords(ctx, mcprotocol.DeviceD, head, total)
	if err != nil {
		t.Fatalf("ReadWords: %v", err)
	}
	t.Logf("書き込み後 D%d〜D%d: %04X", head, head+total-1, raw)
	want := []uint16{
		0x0000, 0x3F80, // 1.0f
		0x0000, 0xBFC0, // -1.5f
		0x0FDB, 0x4049, // 3.1415927f
		0x0000, 0x0000, 0x0000, 0x3FF0, // 1.0
		0x2D18, 0x5444, 0x21FB, 0xC009, // -π
		0x759C, 0x8800, 0xE43C, 0x7E37, // 1e300
	}
	if !reflect.DeepEqual(raw, want) {
		t.Errorf("ワード配置が不正\ngot  %04X\nwant %04X", raw, want)
	}

	got32, err := mcprotocol.ReadFloat32s(ctx, c, mcprotocol.DeviceD, head, uint16(len(f32)))
	if err != nil {
		t.Fatalf("ReadFloat32s: %v", err)
	}
	if !reflect.DeepEqual(got32, f32) {
		t.Errorf("float32 読み戻し不一致: got %v want %v", got32, f32)
	}
	got64, err := mcprotocol.ReadFloat64s(ctx, c, mcprotocol.DeviceD, h64, uint16(len(f64)))
	if err != nil {
		t.Fatalf("ReadFloat64s: %v", err)
	}
	if !reflect.DeepEqual(got64, f64) {
		t.Errorf("float64 読み戻し不一致: got %v want %v", got64, f64)
	}

	// 上限ちょうどの点数で 1 回の要求が通ること（読み出しのみ）
	if _, err := mcprotocol.ReadFloat32s(ctx, c, mcprotocol.DeviceD, head, mcprotocol.MaxWordPoints/2); err != nil {
		t.Errorf("ReadFloat32s 480 点: %v", err)
	}
	if _, err := mcprotocol.ReadFloat64s(ctx, c, mcprotocol.DeviceD, head, mcprotocol.MaxWordPoints/4); err != nil {
		t.Errorf("ReadFloat64s 240 点: %v", err)
	}
}

// 点数と値の境界。D(floatd)〜D(floatd+959) の 960 語を書き換える。
func TestRealPLCFloatBoundaries(t *testing.T) {
	c, head := realPLCFloatSetup(t, mcprotocol.MaxWordPoints)
	ctx := context.Background()
	dev := mcprotocol.DeviceD
	last := head + mcprotocol.MaxWordPoints - 1

	t.Run("値の境界/float32", func(t *testing.T) {
		bits := []uint32{
			0x00000000, // +0
			0x80000000, // -0
			0x7F7FFFFF, // 最大値
			0xFF7FFFFF, // 負の最大値
			0x00800000, // 最小の正規化数
			0x007FFFFF, // 最大の非正規化数
			0x00000001, // 最小の非正規化数
			0x80000001, // 負の最小の非正規化数
			0x7F800000, // +Inf
			0xFF800000, // -Inf
			0x7FC00000, // NaN
			0xFFFFFFFF, // NaN（符号・ペイロードすべて 1）
		}
		in := make([]float32, len(bits))
		wantRaw := make([]uint16, 0, len(bits)*2)
		for i, b := range bits {
			in[i] = math.Float32frombits(b)
			wantRaw = append(wantRaw, uint16(b), uint16(b>>16))
		}
		if err := mcprotocol.WriteFloat32s(ctx, c, dev, head, in); err != nil {
			t.Fatalf("WriteFloat32s: %v", err)
		}
		raw, err := c.ReadWords(ctx, dev, head, uint16(len(wantRaw)))
		if err != nil {
			t.Fatalf("ReadWords: %v", err)
		}
		if !reflect.DeepEqual(raw, wantRaw) {
			t.Errorf("PLC 上のワードが不正\ngot  %04X\nwant %04X", raw, wantRaw)
		}
		got, err := mcprotocol.ReadFloat32s(ctx, c, dev, head, uint16(len(in)))
		if err != nil {
			t.Fatalf("ReadFloat32s: %v", err)
		}
		for i, b := range bits {
			if g := math.Float32bits(got[i]); g != b {
				t.Errorf("[%d] ビット列不一致: got %08X want %08X", i, g, b)
			}
		}
	})

	t.Run("値の境界/float64", func(t *testing.T) {
		bits := []uint64{
			0x0000000000000000, // +0
			0x8000000000000000, // -0
			0x7FEFFFFFFFFFFFFF, // 最大値
			0xFFEFFFFFFFFFFFFF, // 負の最大値
			0x0010000000000000, // 最小の正規化数
			0x000FFFFFFFFFFFFF, // 最大の非正規化数
			0x0000000000000001, // 最小の非正規化数
			0x8000000000000001, // 負の最小の非正規化数
			0x7FF0000000000000, // +Inf
			0xFFF0000000000000, // -Inf
			0x7FF8000000000000, // NaN
			0xFFFFFFFFFFFFFFFF, // NaN（符号・ペイロードすべて 1）
		}
		in := make([]float64, len(bits))
		wantRaw := make([]uint16, 0, len(bits)*4)
		for i, b := range bits {
			in[i] = math.Float64frombits(b)
			wantRaw = append(wantRaw, uint16(b), uint16(b>>16), uint16(b>>32), uint16(b>>48))
		}
		h := head + 100
		if err := mcprotocol.WriteFloat64s(ctx, c, dev, h, in); err != nil {
			t.Fatalf("WriteFloat64s: %v", err)
		}
		raw, err := c.ReadWords(ctx, dev, h, uint16(len(wantRaw)))
		if err != nil {
			t.Fatalf("ReadWords: %v", err)
		}
		if !reflect.DeepEqual(raw, wantRaw) {
			t.Errorf("PLC 上のワードが不正\ngot  %04X\nwant %04X", raw, wantRaw)
		}
		got, err := mcprotocol.ReadFloat64s(ctx, c, dev, h, uint16(len(in)))
		if err != nil {
			t.Fatalf("ReadFloat64s: %v", err)
		}
		for i, b := range bits {
			if g := math.Float64bits(got[i]); g != b {
				t.Errorf("[%d] ビット列不一致: got %016X want %016X", i, g, b)
			}
		}
	})

	t.Run("点数の下限/1点", func(t *testing.T) {
		// 範囲の末尾に 1 点ずつ書き、末尾のワードまで届くことを確かめる
		if err := mcprotocol.WriteFloat32s(ctx, c, dev, last-1, []float32{-2.5}); err != nil {
			t.Fatalf("WriteFloat32s 1 点: %v", err)
		}
		got32, err := mcprotocol.ReadFloat32s(ctx, c, dev, last-1, 1)
		if err != nil || len(got32) != 1 || got32[0] != -2.5 {
			t.Fatalf("ReadFloat32s 1 点: got %v err=%v", got32, err)
		}
		if err := mcprotocol.WriteFloat64s(ctx, c, dev, last-3, []float64{-math.E}); err != nil {
			t.Fatalf("WriteFloat64s 1 点: %v", err)
		}
		got64, err := mcprotocol.ReadFloat64s(ctx, c, dev, last-3, 1)
		if err != nil || len(got64) != 1 || got64[0] != -math.E {
			t.Fatalf("ReadFloat64s 1 点: got %v err=%v", got64, err)
		}
		raw, err := c.ReadWords(ctx, dev, last, 1)
		if err != nil || raw[0] != uint16(math.Float64bits(-math.E)>>48) {
			t.Fatalf("D%d が最上位ワードでない: got %04X err=%v", last, raw, err)
		}
	})

	t.Run("点数の上限/float32 480点", func(t *testing.T) {
		in := make([]float32, mcprotocol.MaxWordPoints/2)
		for i := range in {
			in[i] = float32(i)*1.25 - 300 // 全点異なる値
		}
		if err := mcprotocol.WriteFloat32s(ctx, c, dev, head, in); err != nil {
			t.Fatalf("WriteFloat32s 480 点: %v", err)
		}
		got, err := mcprotocol.ReadFloat32s(ctx, c, dev, head, uint16(len(in)))
		if err != nil {
			t.Fatalf("ReadFloat32s 480 点: %v", err)
		}
		if !reflect.DeepEqual(got, in) {
			t.Fatalf("480 点の読み戻し不一致")
		}
		raw, err := c.ReadWords(ctx, dev, last, 1)
		if err != nil || raw[0] != uint16(math.Float32bits(in[len(in)-1])>>16) {
			t.Fatalf("D%d が最終点の上位ワードでない: got %04X err=%v", last, raw, err)
		}
	})

	t.Run("点数の上限/float64 240点", func(t *testing.T) {
		in := make([]float64, mcprotocol.MaxWordPoints/4)
		for i := range in {
			in[i] = float64(i)*math.Pi - 1e6
		}
		if err := mcprotocol.WriteFloat64s(ctx, c, dev, head, in); err != nil {
			t.Fatalf("WriteFloat64s 240 点: %v", err)
		}
		got, err := mcprotocol.ReadFloat64s(ctx, c, dev, head, uint16(len(in)))
		if err != nil {
			t.Fatalf("ReadFloat64s 240 点: %v", err)
		}
		if !reflect.DeepEqual(got, in) {
			t.Fatalf("240 点の読み戻し不一致")
		}
		raw, err := c.ReadWords(ctx, dev, last, 1)
		if err != nil || raw[0] != uint16(math.Float64bits(in[len(in)-1])>>48) {
			t.Fatalf("D%d が最終点の最上位ワードでない: got %04X err=%v", last, raw, err)
		}
	})

	t.Run("範囲外の点数は通信前にエラー", func(t *testing.T) {
		before, err := c.ReadWords(ctx, dev, head, mcprotocol.MaxWordPoints)
		if err != nil {
			t.Fatal(err)
		}
		checks := map[string]error{}
		for _, n := range []uint16{0, 481, 32768} {
			_, err := mcprotocol.ReadFloat32s(ctx, c, dev, head, n)
			checks["ReadFloat32s "+strconv.Itoa(int(n))] = err
		}
		for _, n := range []uint16{0, 241, 16384} {
			_, err := mcprotocol.ReadFloat64s(ctx, c, dev, head, n)
			checks["ReadFloat64s "+strconv.Itoa(int(n))] = err
		}
		for _, n := range []int{0, 481} {
			checks["WriteFloat32s "+strconv.Itoa(n)] = mcprotocol.WriteFloat32s(ctx, c, dev, head, make([]float32, n))
		}
		for _, n := range []int{0, 241, 16385} {
			checks["WriteFloat64s "+strconv.Itoa(n)] = mcprotocol.WriteFloat64s(ctx, c, dev, head, make([]float64, n))
		}
		for name, err := range checks {
			if err == nil {
				t.Errorf("%s 点がエラーにならなかった", name)
			} else if _, isPLC := err.(*mcprotocol.EndCodeError); isPLC {
				t.Errorf("%s 点が PLC まで届いた: %v", name, err)
			}
		}
		// 拒否された書き込みが PLC に届いていないこと、接続が使えることを確かめる
		after, err := c.ReadWords(ctx, dev, head, mcprotocol.MaxWordPoints)
		if err != nil {
			t.Fatalf("エラー後の読み出しに失敗: %v", err)
		}
		if !reflect.DeepEqual(after, before) {
			t.Fatal("範囲外の書き込みで PLC の値が変わった")
		}
	})
}

// D の最終番号をまたぐ読み書きは PLC がエラーを返し、範囲内のワードも書き換わらないこと。
func TestRealPLCFloatDeviceEnd(t *testing.T) {
	address := os.Getenv("PLCCMD_E2E_ADDRESS")
	lastEnv := os.Getenv("PLCCMD_E2E_DLAST")
	if address == "" || lastEnv == "" {
		t.Skip("PLCCMD_E2E_ADDRESS / PLCCMD_E2E_DLAST が未設定のためスキップ")
	}
	n, err := strconv.ParseUint(lastEnv, 0, 32)
	if err != nil || n < 7 {
		t.Fatalf("PLCCMD_E2E_DLAST の値が不正: %q", lastEnv)
	}
	last := uint32(n)
	ctx := context.Background()
	dev := mcprotocol.DeviceD
	c := realPLCConnect(t, address)

	// 最終番号の確認: D(last) は読めて D(last+1) は読めない
	if _, err := c.ReadWords(ctx, dev, last, 1); err != nil {
		t.Fatalf("D%d が読めない（PLCCMD_E2E_DLAST が実機と合っていない）: %v", last, err)
	}
	if _, err := c.ReadWords(ctx, dev, last+1, 1); err == nil {
		t.Fatalf("D%d が読めた（PLCCMD_E2E_DLAST が実機と合っていない）", last+1)
	}

	backupD(t, c, last-7, 8)

	// 範囲内の 8 語に目印を書いておき、はみ出す書き込みで変わらないことを確かめる
	marker := []uint16{0xA5A0, 0xA5A1, 0xA5A2, 0xA5A3, 0xA5A4, 0xA5A5, 0xA5A6, 0xA5A7}
	if err := c.WriteWords(ctx, dev, last-7, marker); err != nil {
		t.Fatalf("目印を書けない: %v", err)
	}

	wantPLCError := func(t *testing.T, name string, err error) {
		t.Helper()
		var ece *mcprotocol.EndCodeError
		if !errors.As(err, &ece) {
			t.Errorf("%s: PLC のエラーにならなかった: %v", name, err)
			return
		}
		t.Logf("%s: 終了コード 0x%04X", name, ece.Code)
	}
	unchanged := func(t *testing.T, name string) {
		t.Helper()
		got, err := c.ReadWords(ctx, dev, last-7, 8)
		if err != nil {
			t.Fatalf("%s の後に読めない: %v", name, err)
		}
		if !reflect.DeepEqual(got, marker) {
			t.Errorf("%s で範囲内のワードが書き換わった\ngot  %04X\nwant %04X", name, got, marker)
		}
	}

	t.Run("はみ出す読み出し", func(t *testing.T) {
		_, err := mcprotocol.ReadFloat32s(ctx, c, dev, last-1, 2)
		wantPLCError(t, "ReadFloat32s 1 語はみ出し", err)
		_, err = mcprotocol.ReadFloat32s(ctx, c, dev, last, 1)
		wantPLCError(t, "ReadFloat32s 上位語だけはみ出し", err)
		_, err = mcprotocol.ReadFloat64s(ctx, c, dev, last-2, 1)
		wantPLCError(t, "ReadFloat64s 1 語はみ出し", err)
		_, err = mcprotocol.ReadFloat64s(ctx, c, dev, last+1-mcprotocol.MaxWordPoints+1, mcprotocol.MaxWordPoints/4)
		wantPLCError(t, "ReadFloat64s 240 点で 1 語はみ出し", err)
		_, err = mcprotocol.ReadFloat32s(ctx, c, dev, last+1, 1)
		wantPLCError(t, "ReadFloat32s 範囲外の先頭", err)
	})

	t.Run("はみ出す書き込み", func(t *testing.T) {
		wantPLCError(t, "WriteFloat32s 1 語はみ出し",
			mcprotocol.WriteFloat32s(ctx, c, dev, last-1, []float32{1, 2}))
		unchanged(t, "WriteFloat32s 1 語はみ出し")
		wantPLCError(t, "WriteFloat32s 上位語だけはみ出し",
			mcprotocol.WriteFloat32s(ctx, c, dev, last, []float32{1}))
		unchanged(t, "WriteFloat32s 上位語だけはみ出し")
		wantPLCError(t, "WriteFloat64s 1 語はみ出し",
			mcprotocol.WriteFloat64s(ctx, c, dev, last-2, []float64{1}))
		unchanged(t, "WriteFloat64s 1 語はみ出し")
		wantPLCError(t, "WriteFloat64s 2 点目がはみ出し",
			mcprotocol.WriteFloat64s(ctx, c, dev, last-6, []float64{1, 2}))
		unchanged(t, "WriteFloat64s 2 点目がはみ出し")
	})

	t.Run("末尾ちょうどの書き込み", func(t *testing.T) {
		if err := mcprotocol.WriteFloat32s(ctx, c, dev, last-1, []float32{-2.5}); err != nil {
			t.Fatalf("WriteFloat32s: %v", err)
		}
		if got, err := mcprotocol.ReadFloat32s(ctx, c, dev, last-1, 1); err != nil || got[0] != -2.5 {
			t.Fatalf("ReadFloat32s: got %v err=%v", got, err)
		}
		if err := mcprotocol.WriteFloat64s(ctx, c, dev, last-3, []float64{-math.E}); err != nil {
			t.Fatalf("WriteFloat64s: %v", err)
		}
		if got, err := mcprotocol.ReadFloat64s(ctx, c, dev, last-3, 1); err != nil || got[0] != -math.E {
			t.Fatalf("ReadFloat64s: got %v err=%v", got, err)
		}
	})
}
