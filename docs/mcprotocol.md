# mcprotocol パッケージ

`github.com/terayu/plccmd/mcprotocol` は MC プロトコル 3E フレーム・**バイナリコード**のクライアントです。モジュール直下の公開パッケージなので、別プロジェクトからも import できます。

```go
import "github.com/terayu/plccmd/mcprotocol"
```

## 使い方

```go
ctx := context.Background()
cfg := mcprotocol.DefaultConfig("192.168.1.10:5002")

var c mcprotocol.Client
c, err := mcprotocol.NewUDPClient(ctx, cfg)   // TCP なら NewTCPClient(ctx, cfg)
if err != nil {
    log.Fatal(err)
}
defer c.Close()

words, err := c.ReadWords(ctx, mcprotocol.DeviceD, 100, 7)   // D100〜D106
bits,  err := c.ReadBits(ctx, mcprotocol.DeviceM, 100, 4)    // M100〜M103
err = c.WriteWords(ctx, mcprotocol.DeviceZR, 0, []uint16{1, 2, 3})
err = c.WriteBits(ctx, mcprotocol.DeviceY, 0x20, []bool{true, false})
dw, err := mcprotocol.ReadDWords(ctx, c, mcprotocol.DeviceD, 200, 2)          // D200〜D203
err = mcprotocol.WriteDWords(ctx, c, mcprotocol.DeviceD, 200, []uint32{70000})
f32, err := mcprotocol.ReadFloat32s(ctx, c, mcprotocol.DeviceD, 300, 2)       // D300〜D303
f64, err := mcprotocol.ReadFloat64s(ctx, c, mcprotocol.DeviceD, 400, 1)       // D400〜D403
```

## `Client` インターフェース

`*UDPClient` と `*TCPClient` の両方が実装します。

```go
type Client interface {
    ReadWords(ctx context.Context, dev DeviceCode, head uint32, points uint16) ([]uint16, error)
    WriteWords(ctx context.Context, dev DeviceCode, head uint32, values []uint16) error
    ReadBits(ctx context.Context, dev DeviceCode, head uint32, points uint16) ([]bool, error)
    WriteBits(ctx context.Context, dev DeviceCode, head uint32, values []bool) error
    Close() error
}
```

`head` は**デバイス番号をそのまま 10 進で**渡します。X/Y/B/W/ZR など三菱の表記が 16 進のデバイスは、変換後の値が必要です（`X10` なら `16`、Go のリテラルなら `0x10` と書けます）。

コンストラクタに渡した `ctx` は接続の確立をキャンセルできます。読み書きの各メソッドでは `ctx` は期限の算出に使われ、`Config` のタイムアウトと ctx の期限のうち**早いほう**が締切になります。送信前にキャンセル済みかを確認しますが、**I/O 実行中の割り込みはしません**（打ち切りは締切による）。

## ダブルワード（32bit）

```go
func ReadDWords(ctx context.Context, c Client, dev DeviceCode, head uint32, points uint16) ([]uint32, error)
func WriteDWords(ctx context.Context, c Client, dev DeviceCode, head uint32, values []uint32) error
```

`Client` のメソッドではなくパッケージ関数です。`Client` にメソッドを足すと既存の実装やモックが壊れるため、`ReadWords` / `WriteWords` の上に組み立てています。

- 1 点は 2 ワードで、**下位ワードが先**です（`D200` が下位、`D201` が上位）。この並びは PLC 側の格納規約に依存するため、相手機器が異なる順序なら実機で確認してください。
- 1 回の要求で読み書きするため、上位と下位は同じ要求の中で処理されます。
- 符号付きで扱うときは `int32(v)` で変換します。

## 実数（単精度・倍精度）

```go
func ReadFloat32s(ctx context.Context, c Client, dev DeviceCode, head uint32, points uint16) ([]float32, error)
func WriteFloat32s(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float32) error
func ReadFloat64s(ctx context.Context, c Client, dev DeviceCode, head uint32, points uint16) ([]float64, error)
func WriteFloat64s(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float64) error
```

ダブルワードと同じくパッケージ関数で、IEEE 754 のビット列をワードに分けて読み書きします。

- 単精度は 1 点 2 ワード、倍精度は 1 点 4 ワードで、どちらも**下位ワードが先**です（倍精度なら `D400` が bit0〜15、`D403` が bit48〜63）。
- 1 回の要求で読み書きするため、1 点のワードがちぎれることはありません。
- ビット列をそのまま変換するので、NaN・無限大・非正規化数・-0 も**変換や拒否をせずに**送受信します。PLC 側の実数命令はこれらを演算エラーにするため、書き込む値は呼び出し側で確認してください。

実機（Q シリーズ、2026-12-05）で確かめた実数命令の挙動は次のとおりです（手順は [float-instruction-check.md](./float-instruction-check.md)）。単精度（`E+` / `EMOV`）と倍精度（`ED+` / `EDMOV`）で同じ結果でした。

| 入力 | 加算 `E+` / `ED+` | 転送 `EMOV` / `EDMOV` |
|---|---|---|
| +0、正規化数、最大値 | 正常 | 正常 |
| **-0** | 演算エラー 4140 | そのまま転送 |
| 非正規化数 | 演算エラー 4140 | そのまま転送 |
| ±∞、NaN | 演算エラー 4140 | そのまま転送 |
| 結果が桁あふれ（最大値 + 最大値） | 演算エラー 4141 | — |
| 正規化数どうしで、結果が非正規化数 | エラーなし、**+0 になる** | — |

- エラーになった命令は結果を書き込みません。
- 演算エラーの設定が初期値の「停止」だと、CPU が STOP します。
- Go の計算では -0 が普通に生じます（例: `-1 * 0.0`）。そのまま書くと、加算命令でエラーになる点に注意してください。

### 検査付きの書き込み

```go
func WriteFloat32sChecked(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float32) error
func WriteFloat64sChecked(ctx context.Context, c Client, dev DeviceCode, head uint32, values []float64) error
```

PLC の実数命令がエラーにする値を、書き込む前に取り除くための関数です。制御に使う値は、こちらで書くことを勧めます。

- **-0 は +0 に直して**書きます。
- **非正規化数・±∞・NaN** が 1 つでもあれば `*InvalidFloatError` を返し、**何も書きません**（通信もしません）。
- 引数の `values` は書き換えません。
- 点数の上限や PLC のエラーの返り方は、`WriteFloat32s` / `WriteFloat64s` と同じです。

```go
err := mcprotocol.WriteFloat64sChecked(ctx, c, mcprotocol.DeviceD, 400, vals)
var ife *mcprotocol.InvalidFloatError
if errors.As(err, &ife) {
    log.Printf("vals[%d] = %v は書けない (%s)", ife.Index, ife.Value, ife.Kind) // Kind: "NaN" / "+Inf" / "-Inf" / "denormal"
}
```

検査するのは書き込む値だけです。次の 2 つは、PLC 側で演算した**結果**で起きるので、この関数では防げません。

- 最大値どうしの加算のような桁あふれ（演算エラー 4141）
- 結果が非正規化数になり、+0 に丸められる場合

読み出しの `ReadFloat32s` / `ReadFloat64s` は、ビット列をそのまま返します。転送命令（`EMOV` など）は -0・非正規化数・±∞・NaN もそのまま通すので、PLC 上にこれらの値があれば、そのまま読めます。

## `Config`

```go
type Config struct {
    Address      string        // "IP:ポート"
    DialTimeout  time.Duration // TCP のみ
    ReadTimeout  time.Duration
    WriteTimeout time.Duration

    NetworkNo    byte
    PCNo         byte
    IONo         uint16
    StationNo    byte
    MonitorTimer uint16        // 250ms 単位
}
```

`DefaultConfig(address)` が自局アクセス向けの標準値（ネットワーク番号 `0x00` / PC 番号 `0xFF` / I/O 番号 `0x03FF` / 局番号 `0x00` / 監視タイマ `0x0010`、各タイムアウト 5 秒）を返します。ゼロ値の `Config` をそのまま渡すと PC 番号・I/O 番号が `0` になり PLC に拒否されるため、`DefaultConfig` を起点に必要な項目だけ変更してください。

## デバイスコード

`DeviceCode` 型で表します。`String()` で名前が、`IsBit()` でビットアクセスの可否が得られます。

### ビットデバイス（ビット単位・ワード単位の両方でアクセス可能）

| 定数 | 値 | デバイス |
|---|---|---|
| `DeviceX` | `0x9C` | 入力 |
| `DeviceY` | `0x9D` | 出力 |
| `DeviceM` | `0x90` | 内部リレー |
| `DeviceL` | `0x92` | ラッチリレー |
| `DeviceB` | `0xA0` | リンクリレー |
| `DeviceTS` | `0xC1` | タイマ接点 |
| `DeviceTC` | `0xC0` | タイマコイル |
| `DeviceCS` | `0xC4` | カウンタ接点 |
| `DeviceCC` | `0xC3` | カウンタコイル |

ワード単位でアクセスすると 1 ワード = 16 点として扱われます。

### ワードデバイス（ワード単位のみ）

| 定数 | 値 | デバイス |
|---|---|---|
| `DeviceD` | `0xA8` | データレジスタ |
| `DeviceW` | `0xB4` | リンクレジスタ |
| `DeviceR` | `0xAF` | ファイルレジスタ |
| `DeviceZR` | `0xB0` | ファイルレジスタ(連番アクセス) |
| `DeviceTN` | `0xC2` | タイマ現在値 |
| `DeviceCN` | `0xC5` | カウンタ現在値 |

ワードデバイスに `ReadBits` / `WriteBits` を呼ぶと、通信する前にエラーになります。

> T と C はデバイスとして 3 つの実体（接点・コイル・現在値）を持つため、`DeviceTS` / `DeviceTC` / `DeviceTN`、`DeviceCS` / `DeviceCC` / `DeviceCN` に分かれています。

## エラー

PLC が 0 以外の終了コードを返した場合は `*EndCodeError` になります。

```go
var ece *mcprotocol.EndCodeError
if errors.As(err, &ece) {
    log.Printf("PLC error 0x%04X", ece.Code)
}
```

それ以外（接続失敗、タイムアウト、フレーム不正、引数不正）は通常の error です。

## 点数の上限

| アクセス | 上限 |
|---|---|
| ワード単位 | 960 点（`MaxWordPoints`） |
| ビット単位 | 3584 点（`MaxBitPoints`） |
| ダブルワード | 480 点（`MaxWordPoints/2`） |
| 単精度実数 | 480 点（`MaxWordPoints/2`） |
| 倍精度実数 | 240 点（`MaxWordPoints/4`） |

上限超過と 0 点は、通信する前にエラーになります。

## フレーム構造

### 要求フレーム

ヘッダは 11 バイトです。数値はすべてリトルエンディアンです。

| オフセット | 長さ | 内容 |
|---|---|---|
| 0 | 2 | サブヘッダ `0x50 0x00` |
| 2 | 1 | ネットワーク番号 |
| 3 | 1 | PC 番号 |
| 4 | 2 | 要求先ユニット I/O 番号 |
| 6 | 1 | 要求先ユニット局番号 |
| 7 | 2 | 要求データ長 = `2 + len(要求データ)` |
| 9 | 2 | 監視タイマ |
| 11 | n | 要求データ |

### 要求データ

| オフセット | 長さ | 内容 |
|---|---|---|
| 0 | 2 | コマンド（`CommandBatchRead` = `0x0401` / `CommandBatchWrite` = `0x1401`） |
| 2 | 2 | サブコマンド（`SubcommandWord` = `0x0000` / `SubcommandBit` = `0x0001`） |
| 4 | 3 | 先頭デバイス番号 |
| 7 | 1 | デバイスコード |
| 8 | 2 | デバイス点数 |
| 10 | — | 書き込みデータ（書き込み時のみ） |

ビット単位かワード単位かは**サブコマンドだけ**で決まり、コマンドは共通です。

### 応答フレーム

| オフセット | 長さ | 内容 |
|---|---|---|
| 0 | 2 | サブヘッダ `0xD0 0x00` |
| 2 | 5 | ルート情報 |
| 7 | 2 | 応答データ長 |
| 9 | 2 | 終了コード（`0x0000` が正常） |
| 11 | n | 応答データ（読み出し時のみ） |

### ビットデータの詰め方

ビット単位では **1 バイトに 2 点**が詰められます。上位 4 ビットが先頭の点、下位 4 ビットが次の点です。点数が奇数のとき、書き込み要求では末尾の下位 4 ビットが 0 になります。

```
[true, false, true] → 0x10 0x10
                        │ │  └── 3点目 = true（上位ニブル）
                        │ └───── 2点目 = false（下位ニブル）
                        └─────── 1点目 = true（上位ニブル）
```

データ部の長さは `(点数+1)/2` バイトです。

## UDP と TCP の違い

| | `UDPClient` | `TCPClient` |
|---|---|---|
| 応答サブヘッダの検証 | ○ | ○ |
| 応答長・データ長の検証 | ○ | ○ |
| 点数の範囲チェック | ○ | ○ |
| `DialTimeout` | 未使用（`DialUDP` はハンドシェイクしない） | 使用 |
| 要求と応答の対応付け | **不可** | 可 |

3E フレームには 4E のようなシリアル番号が無いため、UDP では応答が `ReadTimeout` を超えて遅延すると、以降ずっと 1 つずれた応答を読み続けます。確実性が必要な用途では `TCPClient` を使ってください。

## 未対応

- ランダム読み書き、モニタ登録などの一括読み書き以外のコマンド
- ASCII コード、4E / 1E フレーム
- 上表以外のデバイス（SM/SD/F/V/S/Z/SB/SW/DX/DY など）
