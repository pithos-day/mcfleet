# プリセットと設定

サーバーの作り方と記録の取り方を決めるプリセットと、mcfleet 全体の設定の書き方。

## プリセットの置き場所

| 種類 | 場所 | 組み込み |
|---|---|---|
| サーバー用 | `~/.config/mcfleet/presets/server/<名前>.toml` | `default`（バニラ）、`paper`、[`paper-vanilla`](#paper-vanilla) |
| ログ用 | `~/.config/mcfleet/presets/log/<名前>.toml` | `standard` |

- 組み込みと同じ名前のファイルを置くと、そちらを優先する。
- `mcfleet preset show <名前>` で、解決した後の全項目を確認できる（ログ用は `--log` を付ける）。
- 作成時に、解決した設定をサーバーへ写す。後からプリセットを変えても、`preset apply` するまで既存のサーバーは変わらない。
- 未知の項目や値の誤りは、ファイル名と項目名を示してエラーにする。

## 継承と優先順位

`extends = "<名前>"` で、同じ種類のプリセットを1つ継承する。後のものほど優先する。

1. 組み込みの既定値
2. 継承元
3. プリセット自身
4. `create` の `--set キー=値`（`--log` はログ用プリセットを差し替える）

表（`[properties]` など）は項目ごとに合成し、配列（`plugins` など）は丸ごと置き換える。`description` は継承しない。`--set` で指定した値は `preset apply` のときも優先する。

## サーバー用プリセット

```toml
description = "建築用"
extends = "default"
log_preset = "standard"

version = "26.4.1"
loader = "paper"
build = 90
plugins = ["~/jars/example.jar"]
log4mc = "0.3.0"
java_args = ["-XX:+UseZGC"]
stop_timeout_sec = 60
memory = { min = "1G", max = "4G" }
restart = { policy = "on-failure", max_retries = 3 }
world = { seed = 12345 }

[properties]
difficulty = "hard"
white-list = true

[gamerules]
keep_inventory = true

[files]
"config/paper-global.yml" = "~/conf/paper-global.yml"

[players]
whitelist = [{ name = "Kai", uuid = "a3ed28af-f8c4-3716-8747-f0cacbac5ba1" }]
ops = [{ name = "Kai", uuid = "a3ed28af-f8c4-3716-8747-f0cacbac5ba1", level = 4 }]

[init]
commands = ["time set noon"]
```

| 項目 | 既定値 | 内容 |
|---|---|---|
| `log_preset` | `"standard"` | 使うログ用プリセット |
| `version` | `"latest"` | 版。`latest` は、作成時の最新の正式版に固定する |
| `loader` | `"vanilla"` | `vanilla` か `paper`。作成後は変えられない |
| `build` | `"latest"` | Paper のビルド番号。`latest` は、作成時の最新に固定する |
| `plugins` | `[]` | `plugins/` に入れる jar。Paper だけで使える |
| `log4mc` | なし | 記録用プラグイン [log4mc](#log4mc) の版。mcfleet が取得して入れる。Paper だけで使える |
| `java_args` | `[]` | Java に渡す引数。`-Xms` と `-Xmx` は `memory` で指定する |
| `stop_timeout_sec` | `60` | 停止を待つ秒数 |
| `memory.min` / `max` | `"1G"` / `"3G"` | ヒープの大きさ。実際の使用量はこれより多い |
| `restart.policy` | `"no"` | `on-failure` なら、異常終了したときに再起動する |
| `restart.max_retries` | なし | 続けて再起動する回数の上限。`on-failure` では必須 |
| `world.seed` | 空 | シード値。空ならランダム。`from` とは同時に指定できない |
| `world.from` | なし | 複製して使う、既存のワールドのフォルダ |
| `properties` | 空 | `server.properties` の項目 |
| `gamerules` | 空 | ゲームルール。起動するたびに設定する |
| `files` | 空 | 「サーバー内の相対パス = 元のファイルかフォルダ」。作成時と `preset apply` で写す。`builtin:` で始まるパスは、[組み込みのファイル](#paper-vanilla)を指す |
| `players.whitelist` / `ops` | 空 | 最初から登録しておくプレイヤー。`level` の既定は 4 |
| `init.commands` | `[]` | 最初の起動で1回だけ実行するコマンド |

- パスは、絶対パスか `~/` で始める。
- ポート、RCON、待ち受けるアドレス、`level-name` などは mcfleet が決めるので、`properties` には書けない。ゲームのポートは、`create` と `clone` の `--port` か、`mcfleet port <名前> <番号>` で指定できる（`ports.min` / `max` / `exclude` の制限は受けない）。`log-ips` は、ログ用プリセットの `privacy.ip` に従う。
- パスワード類は書けない。

### log4mc

`log4mc = "0.3.0"` のように版を指定すると、GitHub のリリースから jar を取得して入れる。組み込みの `paper` では、はじめから指定してある。

- 使えるのは、mcfleet に SHA-256 を登録してある版だけ。配布元で中身が差し替えられていれば、使わずに失敗する。`latest` は指定できない。
- 新しい版は、mcfleet を更新すると使えるようになる。既にあるサーバーには、`preset apply` で入れる。
- 継承元の指定を打ち消すときは、`log4mc = false` と書く。
- 自分でビルドした jar を使うときは、`log4mc = false` にして `plugins` で場所を指定する。

### paper-vanilla

`paper` を継承し、Paper がバニラから変えている挙動を、設定できる範囲で元に戻すプリセット。Paper 26.4 以降で使う（26.3 以前は、設定ファイルの構成が違う）。

```sh
mcfleet create tech --preset paper-vanilla
```

- **戻すもの:** TNT・レール・砂の複製、岩盤の破壊、モブの湧き方、離れたモブの動作、エンティティが見える範囲、1 tick に処理する TNT の数、ホッパー、押し合い、ファントムなど。同じ IP アドレスからの連続した接続の制限も外し、無人になって60秒たつとバニラと同じく一時停止する。
- **戻さないもの:** クラッシュや荒らしへの対策（パケット数の制限、本や NBT の検査、重複した UUID の処理など）。
- **戻せないもの:** 設定がなく、Paper のままになる挙動。例: 爆発の火が周りにつかない（[#11999](https://github.com/PaperMC/Paper/issues/11999)）、乱数の調整ができない、一部のトリップワイヤーの複製装置が動かない。完全なバニラが必要なら `default` を使う。

設定は、組み込みのファイルを `files` で `config/` に写している。`preset apply` すると、サーバー側で `config/` の2つのファイルに加えた変更は消える。自分の設定に差し替えるには、継承して同じ場所を指定する。

```toml
extends = "paper-vanilla"

[files]
"config/paper-global.yml" = "~/conf/paper-global.yml"
```

## ログ用プリセット

記録は Paper のプラグイン log4mc が行う。サーバー用プリセットで [log4mc](#log4mc) を入れていないと、伏せ字のほかは効かない。

| 項目 | 既定値 | 内容 |
|---|---|---|
| `spectators` | `false` | スペクテイターの行動や動きも記録するか。`false` でも、参加と退出、`gamemode_change`、`death`、`chat` は記録する |
| `events.<種類>` | `chat` だけ `false` | 記録する出来事。下の一覧から選ぶ |
| `privacy.ip` | `false` | IP アドレスを記録するか |
| `samples.interval_sec` | `10` | 状態を取る間隔（秒）。0 で無効 |
| `samples.fields` | `["position", "health", "food", "xp", "environment"]` | 取る項目。`inventory` も選べる |
| `tracks.interval_ticks` | `4` | 細かい動きを取る間隔（tick）。0 で無効 |
| `totals.interval_sec` | `60` | プレイ時間や移動距離の途中経過を書く間隔（秒） |
| `load.interval_sec` | `10` | サーバーの負荷（`server_load`）を書く間隔（秒）。0 で無効 |
| `retention.keep_runs` | `0` | `log prune` で残す起動回の数。0 は無制限 |
| `metrics` | `[]` | 独自の集計項目 |

出来事の種類: `death`、`advancement`、`chat`、`block_break`、`block_break_abort`、`block_place`、`explosion`、`block_burn`、`entity_block_break`、`craft`、`consume`、`kill`、`damage`、`mob_target`、`effect`、`gamemode_change`、`teleport`、`world_change`、`respawn`、`enchant`、`anvil`、`grindstone`、`attack`、`shoot`、`interact`、`item_pickup`、`item_drop`、`inventory_change`、`container`、`mark`、`activity`。参加と退出は、いつも記録する。`explosion`（爆発）、`block_burn`（延焼）、`entity_block_break`（モブや飛び道具）は、プレイヤーが直接壊していないブロックの記録で、log4mc 0.2.0 以降で使える。

次のものは、log4mc 0.3.0 以降で使える。それより前の版では無視され、スペクテイターはいつも記録される。

- `spectators`、`load`、`samples.fields` の `environment`（時刻、天気、明るさ）
- `block_break_abort`（途中でやめた採掘）、`mob_target`（モブに狙われ始めた時と、狙われなくなった時）、`effect`（ステータス効果の始まりと終わり）、`gamemode_change`、`teleport`
- `mark`、`activity`（[コマンドで書き込む目印と行動](records.md#目印と行動を書き込む)）

`events` と `samples` を切った起動回では、関係する集計が 0 ではなく「記録なし」になる。

## 独自の集計項目

```toml
[[metrics]]
name = "diamonds"
label = "ダイヤ鉱石"
source = "events"
type = "block_break"
where = { "block.type" = ["minecraft:diamond_ore", "minecraft:deepslate_diamond_ore"] }
agg = "count"

[[metrics]]
name = "walked_cm"
source = "totals"
field = "distanceCm.walk"
agg = "sum"
```

| 項目 | 内容 |
|---|---|
| `name` | 英数字と `_`。組み込みの項目と同じ名前は使えない |
| `label` | 表に出す名前。省くと `name` |
| `source` | `events`（出来事）、`samples`（定期的な状態）、`totals`（累計） |
| `type` | 数える出来事の種類。`events` のときだけ使い、必須 |
| `field` | 計算に使う項目。`block.type` のように `.` でたどる。`agg` が `count` でなければ必須 |
| `where` | 値が一致する行だけを使う。配列なら、どれかに一致すればよい |
| `exclude` | 値が一致する行を除く |
| `agg` | `count`、`sum`、`avg`、`min`、`max`。`totals` では `count` を使えない |

行にある項目は log4mc の[出力の形式](https://github.com/pithos-day/log4mc/blob/main/docs/output.md#出来事)を参照。定義は起動のたびに記録へ写すので、過去の記録に新しい定義を使うときは、`report` に `--log-preset <名前>` を付ける。

## config.toml

`~/.config/mcfleet/config.toml` に置く、mcfleet 全体の設定。なくても動く。

| 項目 | 既定値 | 内容 |
|---|---|---|
| `eula` | `false` | EULA に同意したか。初回の質問に答えると書き込む |
| `default_preset` | 空 | `create` で `--preset` を省いたときのプリセット。`preset default` で変える |
| `ports.min` / `max` | `25700` / `25999` | 自動で割り当てるポートの範囲。1台で2つ使う |
| `ports.exclude` | `[]` | 自動では割り当てないポート。25565、25602〜25604、4960 はいつも避ける |
| `java.search` | `["~/.jdks", "/usr/lib/jvm"]` | Java を探すフォルダ |
| `start.concurrency` | `2` | 同時に起動する台数 |
| `start.timeout_sec` | `300` | 起動の完了を待つ秒数 |
| `memory.overhead` | `"512M"` | 起動前の空きメモリの確認で、ヒープに足して見込む量 |
| `backup.keep` | `5` | サーバーごとに残すバックアップの数 |
