package mcprotocol

import (
	"context"
	"fmt"
	"math"
)

// ReadFloat32s は head から points 点の単精度実数(IEEE 754, 32bit)を読み出す。
//
// 1 点は 2 ワードで、ワード順は ReadDWords と同じく下位が先。
// ビット列をそのまま解釈するため、NaN や無限大も変換せずに返す。points の上限は MaxWordPoints/2。
func ReadFloat32s(ctx context.Context, c Client, dev DeviceCode, head uint32, points uint16) ([]float32, error) {
	dws, err := ReadDWords(ctx, c, dev, head, points)
	if err != nil {
		return nil, err
	}
	values := make([]float32, len(dws))
	for i, v := range dws {
		values[i] = math.Float32frombits(v)
	}
	return values, nil
}

// WriteFloat32s は head から values を単精度実数(IEEE 754, 32bit)として書き込む。
//
// ワード順は ReadFloat32s と同じく下位が先。WriteWords を 1 回だけ呼ぶ。
func WriteFloat32s(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float32) error {
	dws := make([]uint32, len(values))
	for i, v := range values {
		dws[i] = math.Float32bits(v)
	}
	return WriteDWords(ctx, c, dev, head, dws)
}

// ReadFloat64s は head から points 点の倍精度実数(IEEE 754, 64bit)を読み出す。
//
// 1 点は 4 ワードで、最下位ワードが先（head+4i が bit0〜15、head+4i+3 が bit48〜63）。
// 1 点がちぎれないよう、ReadWords を 1 回だけ呼ぶ。points の上限は MaxWordPoints/4。
func ReadFloat64s(ctx context.Context, c Client, dev DeviceCode, head uint32, points uint16) ([]float64, error) {
	if err := validatePoints(int(points), MaxWordPoints/4); err != nil {
		return nil, err
	}

	words, err := c.ReadWords(ctx, dev, head, points*4)
	if err != nil {
		return nil, err
	}
	if len(words) != int(points)*4 {
		return nil, fmt.Errorf("unexpected word count: got %d want %d", len(words), int(points)*4)
	}

	values := make([]float64, points)
	for i := range values {
		w := words[i*4 : i*4+4]
		bits := uint64(w[0]) | uint64(w[1])<<16 | uint64(w[2])<<32 | uint64(w[3])<<48
		values[i] = math.Float64frombits(bits)
	}
	return values, nil
}

// WriteFloat64s は head から values を倍精度実数(IEEE 754, 64bit)として書き込む。
//
// ワード順は ReadFloat64s と同じく最下位が先。WriteWords を 1 回だけ呼ぶ。
func WriteFloat64s(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float64) error {
	if err := validatePoints(len(values), MaxWordPoints/4); err != nil {
		return err
	}

	words := make([]uint16, 0, len(values)*4)
	for _, v := range values {
		bits := math.Float64bits(v)
		words = append(words, uint16(bits), uint16(bits>>16), uint16(bits>>32), uint16(bits>>48))
	}
	return c.WriteWords(ctx, dev, head, words)
}

// InvalidFloatError は WriteFloat32sChecked / WriteFloat64sChecked が
// PLC の実数命令でエラーになる値を見つけたことを表す。
//
//	var ife *mcprotocol.InvalidFloatError
//	if errors.As(err, &ife) {
//		log.Printf("values[%d] = %v (%s)", ife.Index, ife.Value, ife.Kind)
//	}
type InvalidFloatError struct {
	Index int     // values 内の位置
	Value float64 // 問題の値（単精度は float64 に変換して格納）
	Kind  string  // "NaN"、"+Inf"、"-Inf"、"denormal" のいずれか
}

func (e *InvalidFloatError) Error() string {
	return fmt.Sprintf("values[%d] is %s (%v): PLC floating-point instructions reject it", e.Index, e.Kind, e.Value)
}

// WriteFloat32sChecked は WriteFloat32s と同じく書き込むが、その前に値を検査する。
//
// PLC の実数命令（E+ など）が演算エラーにする値を、書き込まないための関数。
//   - -0 は +0 に直して書く
//   - 非正規化数・±Inf・NaN が 1 つでもあれば *InvalidFloatError を返し、何も書かない
//
// values は書き換えない。
func WriteFloat32sChecked(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float32) error {
	out := make([]float32, len(values))
	for i, v := range values {
		b := math.Float32bits(v)
		exp, frac := b>>23&0xFF, b&0x7FFFFF
		switch {
		case b == 0x80000000:
			out[i] = 0
			continue
		case exp == 0xFF && frac != 0:
			return &InvalidFloatError{Index: i, Value: float64(v), Kind: "NaN"}
		case exp == 0xFF:
			return &InvalidFloatError{Index: i, Value: float64(v), Kind: infKind(b>>31 != 0)}
		case exp == 0 && frac != 0:
			return &InvalidFloatError{Index: i, Value: float64(v), Kind: "denormal"}
		}
		out[i] = v
	}
	return WriteFloat32s(ctx, c, dev, head, out)
}

// WriteFloat64sChecked は WriteFloat64s と同じく書き込むが、その前に値を検査する。
// 検査の内容は WriteFloat32sChecked と同じ。values は書き換えない。
func WriteFloat64sChecked(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float64) error {
	out := make([]float64, len(values))
	for i, v := range values {
		b := math.Float64bits(v)
		exp, frac := b>>52&0x7FF, b&(1<<52-1)
		switch {
		case b == 1<<63:
			out[i] = 0
			continue
		case exp == 0x7FF && frac != 0:
			return &InvalidFloatError{Index: i, Value: v, Kind: "NaN"}
		case exp == 0x7FF:
			return &InvalidFloatError{Index: i, Value: v, Kind: infKind(b>>63 != 0)}
		case exp == 0 && frac != 0:
			return &InvalidFloatError{Index: i, Value: v, Kind: "denormal"}
		}
		out[i] = v
	}
	return WriteFloat64s(ctx, c, dev, head, out)
}

func infKind(neg bool) string {
	if neg {
		return "-Inf"
	}
	return "+Inf"
}
