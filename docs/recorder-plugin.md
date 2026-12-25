# 記録用 Paper プラグインの要件

mcfleet で動かす Paper サーバーの出来事を、プレイヤーごとにファイルへ記録するプラグイン。この文書は、プラグインを作る担当者への依頼と、mcfleet との受け渡しの取り決めを兼ねる。

名前は `log4mc`（リポジトリは `pithos-day/log4mc`、配布物は `log4mc.jar`）。決まっていない細部は、実装者が決めてよい。「3. 受け渡しの取り決め」を変えるときは、mcfleet 側も変わるので先に相談する。

## 1. 目的と分担

複数の Minecraft サーバーで Bot や人間を動かし、死亡数、採掘数、プレイ時間などをサーバーや条件ごとに比べたい。そのための元データを取る。

| 担当 | すること |
|---|---|
| プラグイン | ゲーム内の出来事と状態を、起動回のフォルダに JSONL で追記する |
| mcfleet | サーバーの起動、設定の受け渡し、JSONL の取り込み（SQLite）、集計、比較、表示 |

プラグインは**記録だけ**を行う。集計、比較、表示、ゲーム内コマンド、データベースへの書き込みは作らない。

用語:

- **起動回（run）:** サーバーの起動から停止までの1回分。集計の単位。
- **セッション:** 1人のプレイヤーの、参加から退出までの1回分。

### 対象外

- Folia、Spigot、Fabric、バニラへの対応
- 外部への通信（利用状況の送信、更新の確認を含む）
- ゲームの挙動を変える機能

## 2. 環境

| 項目 | 内容 |
|---|---|
| サーバー | Paper 26.4.1（確認に使ったのはビルド 90、BETA） |
| API | Paper API だけを使う。NMS と CraftBukkit の内部クラスは使わない |
| Java | 25 以上で動くこと。手元で動かしている Java は 26.0.1（`~/.jdks/openjdk-26.0.1`） |
| `api-version` | `"26.4"` で読み込まれることを確認済み |
| 依存 | できるだけ増やさない。JSON は Paper に同梱の Gson でよい |
| 配布物 | 単独で動く jar を1つ。ファイル名に版を入れない（mcfleet のプリセットが場所で指すため） |

表示とログの文は日本語で書く。

## 3. 受け渡しの取り決め

### 3.1 起動時に受け取るもの

mcfleet は、Java の起動時にシステムプロパティを1つ付ける。

```
-Dlog4mc.config=/絶対パス/runs/<起動回 ID>/recorder-config.json
```

指す先のファイルの形:

```json
{
  "schema": 1,
  "serverId": "d7c6a0c4868e",
  "runId": "20261226-012448.299-9cf2",
  "outputDir": "/絶対パス/runs/20261226-012448.299-9cf2",
  "events": {
    "session": true,
    "death": true,
    "advancement": true,
    "chat": false,
    "block_break": true,
    "block_place": true,
    "craft": true,
    "consume": true,
    "kill": true,
    "damage": true,
    "world_change": true,
    "respawn": true,
    "enchant": true,
    "anvil": true,
    "grindstone": true,
    "attack": true,
    "shoot": true,
    "interact": true,
    "item_pickup": true,
    "item_drop": true,
    "inventory_change": true,
    "container": true
  },
  "samples": {
    "intervalSec": 10,
    "fields": ["position", "health", "food", "xp"]
  },
  "tracks": { "intervalTicks": 4 },
  "totals": { "intervalSec": 60 },
  "privacy": { "ip": false }
}
```

- `serverId` と `runId` は不透明な文字列として扱う。形から意味を読み取らない。
- 省略された項目には、上の例の値を既定値として使う。
- 知らない項目は無視し、警告を1度だけログに出す。mcfleet が先に新しくなっても動くようにするため。
- `schema` が対応していない値なら、記録を始めず、理由をログに出す。
- `intervalSec` と `intervalTicks` が 0 なら、その記録をしない。`totals.intervalSec` が 0 でも、`session_end` の `totals` は書く。
- `outputDir` は省略できない。値の型が違うときも、記録を始めず、理由をログに出す。

**プロパティがないときは、何も記録しない。** ログに1行出すだけにし、エラーにはしない。

> mcfleet 側は、このプロパティとファイルを渡す部分をまだ実装していない。それまでは、上の形のファイルを手で作り、プリセットの `java_args` でプロパティを渡して試す（「7. 動作確認の方法」）。

### 3.2 書き出すもの

`outputDir` に、次の4つを書く。フォルダは mcfleet が先に作る。ほかの場所には書かない。

| ファイル | 内容 | 書き方 |
|---|---|---|
| `events.jsonl` | 出来事。起きるたびに1行 | 追記だけ |
| `samples.jsonl` | 定期的に取った状態。プレイヤーごとに1行 | 追記だけ |
| `tracks.jsonl` | 細かい間隔で取った動き。変わったときだけ1行（5.3） | 追記だけ |
| `recorder.json` | プラグインの状態と、記録の欠けの有無 | 一時ファイルに書いてから置き換える |

同じフォルダの `run.json`、`console.jsonl`、`recorder-config.json` は mcfleet のものなので、書き換えない。

### 3.3 JSONL の共通の決まり

- UTF-8、1行に1つの JSON、改行は `\n`。1行を途中まで書いた状態が長く残らないよう、行の単位で書く。
- **既にある行を書き換えたり、ファイルを空にしたりしない。** `/reload` などで読み込み直されたときも、続きに追記する。
- 例外は、書き込みの失敗や強制終了で残った、行になっていない末尾の断片だけ。JSON として読めない断片は、続きを書く前に取り除き、`dropped` に数える。
- 項目の追加は `v` を変えずに行ってよい。項目の削除や意味の変更では `v` を上げる。
- 値が分からない項目は、推測で埋めず `null` にする。
- 種類の名前（ブロック、アイテム、エンティティ、ディメンションなど）は、`minecraft:stone` のような名前空間付きのキーで書く。Bukkit の enum 名（`STONE`）は書かない。

すべての行に付ける項目:

| 項目 | 内容 |
|---|---|
| `v` | 形式の版。最初は `1` |
| `instance` | プラグインが有効になるたびに作る、一意な ID |
| `seq` | `instance` の中で 1 から増える番号。ファイルごとに数える。捨てた行の番号は飛ばす。欠けた行を見つけるために使う |
| `at` | 起きた時刻。ISO 8601、ミリ秒とタイムゾーン付き。書いた時刻ではないので、`seq` の順と前後することがある |
| `tick` | `Bukkit.getCurrentTick()` の値 |
| `type` | 出来事の種類。`samples.jsonl` では `sample`、`tracks.jsonl` では `track` |

プレイヤーに関する行に付ける項目（`tracks.jsonl` は量が多いので `session` と `pos` だけ）:

| 項目 | 内容 |
|---|---|
| `player` | `{"uuid": "…", "name": "Kai"}` |
| `session` | セッションの ID。参加ごとに新しくする |
| `gamemode` | `survival` など |
| `pos` | `{"world": "minecraft:overworld", "x": 1.5, "y": 64.0, "z": -3.2}` |

例:

```json
{"v":1,"instance":"a81f…","seq":42,"at":"2026-12-26T01:33:08.120+09:00","tick":1204,"type":"block_break","player":{"uuid":"…","name":"Kai"},"session":"7c0e…","gamemode":"survival","pos":{"world":"minecraft:overworld","x":0.5,"y":64.0,"z":0.5},"block":{"type":"minecraft:stone","x":1,"y":63,"z":0},"tool":"minecraft:iron_pickaxe"}
```

### 3.4 `recorder.json`

記録の開始時、終了時、記録の失敗が起きたときと、30秒ごとに更新する。

```json
{
  "schema": 1,
  "pluginVersion": "1.0.0",
  "serverId": "d7c6a0c4868e",
  "runId": "20261226-012448.299-9cf2",
  "instance": "a81f…",
  "state": "recording",
  "startedAt": "2026-12-26T01:33:00.000+09:00",
  "updatedAt": "2026-12-26T01:33:30.000+09:00",
  "closedAt": null,
  "written": { "events": 42, "samples": 18, "tracks": 260 },
  "dropped": { "events": 0, "samples": 0, "tracks": 0 },
  "skippedSamples": 0,
  "skippedTracks": 0,
  "lastError": null
}
```

- `state` は `recording`、`closed`（最後まで書いて正常に終わった）、`failed`（記録を続けられない）のどれか。
- `closed` になっていない起動回を、mcfleet は「途中までの記録」とみなす。書き残しがあるのに `closed` にしない。
- 読み込み直されたときは、新しい `instance` の内容で置き換える。前の `instance` の欠けが消えないよう、`dropped`、`skippedSamples`、`skippedTracks` は起動回の合計にする。`written` も、ファイルの行数と一致するように起動回の合計にする。
- `skippedSamples` と `skippedTracks` は、飛ばした回数（行数ではない）。
- `lastError` は、最後に起きた失敗の説明。回復しても消さない。

## 4. 記録する出来事

「優先度」が **必須** のものを先に作る。**任意** は、必須が全部動いてからでよい。

| `type` | 優先度 | いつ | 固有の項目 |
|---|---|---|---|
| `session_start` | 必須 | 参加 | `firstJoin`（このワールドに初めて参加したか） |
| `session_end` | 必須 | 退出 | `reason`、`totals`（5.1） |
| `totals` | 必須 | `totals.intervalSec` ごと | `totals`（5.1） |
| `death` | 必須 | 死亡 | 4.1 |
| `advancement` | 必須 | 進捗の達成 | `advancement`（キー）、`announced`（画面に出る進捗か。レシピの解放などは `false`） |
| `block_break` | 必須 | プレイヤーがブロックを壊した | `block`（種類と座標）、`tool` |
| `block_place` | 必須 | プレイヤーがブロックを置いた | `block`（種類と座標） |
| `craft` | 必須 | 作成。かまどの取り出しや取引も含む（4.2） | `item`、`count`、`via` |
| `kill` | 必須 | プレイヤーが生き物を倒した | `victim`（種類。プレイヤーなら `uuid` と `name` も）、`weapon`、`damageType`、`byPlayer`（最後の一撃がプレイヤーのものか） |
| `respawn` | 必須 | リスポーン | `reason`、復活した場所を `pos` に入れる |
| `world_change` | 必須 | ディメンションの移動 | `from`、`to` |
| `consume` | 任意 | 食べる、飲む | `item` |
| `damage` | 任意 | ダメージを受けた | `amount`（軽減後）、`damageType`、`attacker`、`direct`、`health`（受ける前の体力）、`nearby`（4.3） |
| `attack` | 任意 | プレイヤーが生き物にダメージを与えた | `victim`、`amount`、`damageType`、`weapon` |
| `shoot` | 任意 | 矢や雪玉などを放った | `projectile`、`weapon` |
| `enchant` | 任意 | エンチャントテーブルでの付与 | `item`、`enchants`（`{"minecraft:sharpness": 3}`）、`requiredLevel`、`cost`（消費したレベル） |
| `anvil` | 任意 | 金床での作業の完了 | `inputs`、`result`、`cost` |
| `grindstone` | 任意 | 砥石での作業の完了 | `inputs`、`result` |
| `interact` | 任意 | ブロック、エンティティ、手に持った物への右クリック | `action`（`block`、`entity`、`item`）、`hand`、`item`、`block`、`entity` |
| `item_pickup` / `item_drop` | 任意 | アイテムを拾った、捨てた | `item`、`count` |
| `inventory_change` | 任意 | 持ち物の枠の中身が変わった。耐久値だけの変化は書かない | `slot`、`from`、`to`（`{"item": …, "count": …}` か `null`） |
| `container_open` / `container_close` | 任意 | チェストやかまどなどを開いた、閉じた。設定は `container` | `container`、`block`、`entity` |
| `container_change` | 任意 | 開いている入れ物の中身をプレイヤーが動かした。設定は `container` | 上に加えて `changes`（`[{"item": …, "delta": 12}]`。入れたら正、出したら負） |
| `chat` | 任意 | チャット | `message` |

共通の決まり:

- 実際に起きたことだけを記録する。ほかのプラグインが取り消した出来事は記録しない（`EventPriority.MONITOR` と `ignoreCancelled = true`）。
- 出来事を取り消したり、内容を変えたりしない。
- `session_start` は、そのセッションのほかの行より必ず先に書く。`session_end` は最後に書く。
- 停止するときに残っているプレイヤーにも `session_end` を書く（`reason` は `server_stop`）。退出の出来事と重なっても、2行にはしない。
- 記録を始めたときに既に参加しているプレイヤー（`/reload` など）にも、`session_start` を書く。
- `craft` の `count` は、shift クリックでまとめて作ったときも、実際に作られた個数にする。`CraftItemEvent` は1回のクリックの結果しか示さないので、個数を自分で推定する必要がある。`PlayerStatisticIncrementEvent` の `CRAFT_ITEM`（前後の値を持つ）から取れるなら、そちらを勧める。クラフト画面の種類ごとに、実機で個数を確かめること。
- `kill` は、弓や飼いならした動物など、間接的に倒した場合の扱いを決めて README に書く。
- 看板や本の文章、アイテムに付けた名前は、設定にかかわらず記録しない。

### 4.1 `death`

コンソールの死亡文を解析しなくて済むようにするのが、このプラグインの大きな目的の1つ。

| 項目 | 内容 |
|---|---|
| `damageType` | ダメージの種類のキー。例: `minecraft:arrow` |
| `messageKey` | 死亡文の翻訳キー。例: `death.attack.arrow`。翻訳できる文でなければ `null` |
| `message` | 死亡文を英語の1行にしたもの |
| `killer` | 倒した相手の種類。プレイヤーなら `uuid` と `name` も。いなければ `null` |
| `direct` | 直接当たったもの。例: `minecraft:arrow` |
| `weapon` | 使われた武器のアイテム。なければ `null` |
| `keptInventory` | 持ち物を失わなかったか |
| `nearby` | 死亡時の周囲（4.3） |

- 死亡文を隠す設定（ゲームルール `show_death_messages = false`）でも記録する。このとき `message` と `messageKey` は `null` でもよい。
- 使えそうな API: `PlayerDeathEvent.getDamageSource()`、`DamageSource.getDamageType()` / `getCausingEntity()` / `getDirectEntity()`、`PlayerDeathEvent.deathMessage()`

### 4.2 `craft` の `via`

どこで作ったか。`inventory`（手元の 2×2）、`crafting_table`、`furnace`、`blast_furnace`、`smoker`、`merchant`（取引）、`stonecutter`、`smithing`、`loom`、`cartography` のどれか。判別できなければ `null`。

サーバーの統計（`CRAFT_ITEM`）は、かまどの取り出しと取引でも増える。統計と照合できるように全部を記録し、作成だけを数えたいときは mcfleet が `via` で選ぶ。`loom` と `cartography` は統計が増えないので、照合の対象から外す。

### 4.3 `nearby`

`damage` と `death` に付ける、プレイヤーの周囲 16 ブロックにいる生き物。近い順に 16 体まで。

```json
[{"type":"minecraft:zombie","x":1.5,"y":64.0,"z":2.5,"health":20.0}]
```

プレイヤーなら `uuid` と `name` も付ける。

## 5. 累計と定期的な記録

### 5.1 `totals`

プレイ時間や移動距離のように、1回ごとの出来事として書くと多すぎるものは、**セッションの開始からの累計**で書く。差分ではなく累計なので、mcfleet は各セッションの最後の1行だけを使う。異常終了しても、失うのは最後の `totals.intervalSec` 秒分で済む。

| 項目 | 単位 | 内容 |
|---|---|---|
| `playTicks` | tick | プレイ時間 |
| `distanceCm` | cm | 移動手段ごとの距離。例: `{"walk": 1200, "sprint": 300, "boat": 0}` |
| `damageDealt` / `damageTaken` | 体力（ハート半分 = 1） | 与えたダメージと、受けたダメージ |
| `mobKills` / `playerKills` / `deaths` | 回 | 出来事の行の数と照合するため |

- サーバーの統計（`Player.getStatistic`）を参加時に控え、今の値との差を出す方法を勧める。複製したワールドに残る過去の累計が混ざらない。
- 統計の単位はそれぞれ違う。`PLAY_ONE_MINUTE` は名前と違って tick 単位の可能性があり、ダメージは 10 倍の値の可能性がある。実機で確かめてから、上の単位に直すこと。
- 途中で統計を減らされて差が負になったら、0 にせず `null` にする。

### 5.2 `samples.jsonl`

参加中の全プレイヤーについて、`samples.intervalSec` 秒ごとに1行ずつ書く。`fields` にある項目だけを入れる。

| `fields` の値 | 書く項目 |
|---|---|
| `position` | `pos` に `yaw` と `pitch` を足す。含まれないときは `pos` も書かない |
| `health` | `health`、`maxHealth` |
| `food` | `food`、`saturation` |
| `xp` | `xpLevel`、`xpProgress`（0〜1） |
| `inventory` | `inventory`：`[{"slot": 0, "item": "minecraft:stone", "count": 12}]`。空のスロットは書かない。独自の名前や本の中身は書かない |

- 処理が間に合わないときは、ためずにその回を飛ばし、`skippedSamples` に数える。
- 誰も参加していないときは書かない。

### 5.3 `tracks.jsonl`

プレイヤーの動きを後から追うための記録。`tracks.intervalTicks` tick ごとに調べ、前の行から変わったときだけ書く。行がない間は、最後の行の状態が続いている。

| 項目 | 内容 |
|---|---|
| `pos` | `world`、`x`、`y`、`z`、`yaw`、`pitch` |
| `input` | 押している移動キー。`W` `A` `S` `D` と、`J`（ジャンプ）、`N`（スニーク）、`R`（ダッシュ）を並べた文字列。例: `"WR"` |
| `state` | `sneaking`、`sprinting`、`swimming`、`gliding`、`sleeping`、`on_ground` のうち、当てはまるものの配列 |
| `held` | 利き手のアイテム。なければ `null` |
| `vehicle` | 乗っているものの種類。なければ `null` |

- 誰の記録かは、`session` を `session_start` と突き合わせて調べる。
- 書き込みが間に合わないときは、`samples` と同じように飛ばし、`skippedTracks` に数える。
- 映像としての再生（ReplayMod のような、通信の丸ごとの保存）は対象外。

## 6. 満たすべき性質

**サーバーを止めない**

- 記録のどんな失敗でも、サーバーを止めたり、例外をゲームの処理に漏らしたりしない。
- ファイルの読み書きをメインスレッドで行わない。メインスレッドでは必要な値を写し取るだけにし、書き込みは専用のスレッド1本で行う。Bukkit のオブジェクト（`Player` など）を、別のスレッドに渡さない。
- 書き込み待ちの列には上限を付ける。あふれたら捨てて `dropped` に数える。メインスレッドを待たせない。
- 書き込みに失敗したら（ディスク不足など）、間を空けてやり直す。同じ警告をログに出し続けない。

**記録をなくさない**

- 出来事は、起きてから1秒以内にファイルへ書き出す。Java を `kill -9` しても、それより前の記録は読めること。
- 停止するとき（`onDisable`）は、残りを全部書いてから戻る。上限は 10 秒。間に合わなければ、残りの件数を `dropped` に数え、`state` を `failed` にする。mcfleet は既定で 60 秒以内の停止を期待している。
- 欠けを隠さない。`written` と、ファイルの実際の行数が一致すること。

**プライバシー**

- `privacy.ip` が `false` のときは、IP アドレスをどのファイルにも書かない。`true` のときだけ、`session_start` に `ip` を足す。
- `events.chat` が `false` のときは、チャットの本文を書かない。
- プレイヤーが打ったコマンドは、設定にかかわらず記録しない。`/login` のようなパスワードが入りうるため。

**負荷**

- 目安は、20 人がそれぞれ毎秒 5 個のブロックを壊し続けても、プラグインがメインスレッドで使う時間が、平均で 1 tick あたり 1 ミリ秒以下。Paper に同梱の spark で測れる。

## 7. 動作確認の方法

mcfleet のプリセットで jar を指定すると、サーバーの作成時に `plugins/` へ入る。

```toml
# ~/.config/mcfleet/presets/server/recorder-dev.toml
loader = "paper"
version = "26.4.1"
memory = { min = "512M", max = "1G" }
plugins = ["/絶対パス/log4mc.jar"]
java_args = ["-Dlog4mc.config=/絶対パス/recorder-config.json"]   # mcfleet が対応するまでの代わり

[properties]
level-type = "minecraft:flat"
view-distance = 4
online-mode = false
white-list = false
```

```
mcfleet create rec --preset recorder-dev
mcfleet start rec
mcfleet logs rec -f
mcfleet exec rec -- kill Kai
mcfleet stop rec
mcfleet preset apply rec --yes    # jar をビルドし直した後に入れ直す。次の起動から効く
```

この方法では、起動し直しても `outputDir` が同じになる。起動ごとに分けたいときは、ファイルの `runId` と `outputDir` を書き換える。

プレイヤー役には、`minecraft-automaton` の Bot の体が使える。LLM なしで参加だけできる。実行ファイルは開発中に置き換わるので、作業用のフォルダにコピーして使う。制御用ポートは 4960 以外にする。

```
body serve 127.0.0.1:<ポート> ~/ghq/github.com/pithos-day/minecraft-automaton/characters.json <制御用ポート>
```

死亡は `kill <名前>`、進捗は `advancement grant` で起こせる。採掘と作成は、Bot か人間が実際に行う必要がある。

同じマシンで `minecraft-automaton` の検証が動いていることがある。守ること:

- 自分が起動していない Java のプロセスを止めない。`pkill java` のような指定は使わない。
- ポート 25565、25602〜25604、4960 を使わない。
- `minecraft-automaton` のファイルを変更しない。そこでビルドもしない。
- 確認で起動したサーバーは、必ず自分で止める。

## 8. テストと完了条件

**自動テスト**（サーバーなしで動くこと）

- 設定ファイルの読み込み: 省略、知らない項目、対応していない `schema`、壊れた JSON
- JSONL の書き込み: 改行・日本語・絵文字を含む値、列があふれたとき、書き込みの失敗、停止時の書き残し
- `totals` の計算: 途中からの参加、過去の累計があるワールド、値が減ったとき

**実機での完了条件**

1. 2人以上を参加させ、死亡、進捗、採掘、設置、作成、討伐、ディメンションの移動を起こす。必須の `type` がすべて、正しいプレイヤーで記録される。
2. `block_break`、`craft`、`death`、`kill` の数が、`world/players/stats/<UUID>.json` の増えた分と一致する。一致しないものは、理由を README に書く。
3. 落下、溺れ、モブの近接攻撃、弓、`/kill` の5通りの死亡で、`damageType`、`messageKey`、`killer` が正しい。
4. 正常に停止した後、`state` が `closed` になり、全員分の `session_end` がある。
5. Java を `kill -9` した後、最後の行を除いて全行が JSON として読め、失った出来事が1秒分以内に収まる。
6. 統計が残っているワールドを `mcfleet clone` で複製して起動しても、`totals` が 0 から始まる。
7. `-Dlog4mc.config` を付けずに起動しても、サーバーが普通に動き、何も書かれない。
8. 既定の設定で、IP アドレスとチャットの本文がどのファイルにもない。

**納品物**

- ソース一式と、ビルドの手順
- README: 目的、ビルド、設定ファイルの項目、出来事ごとの行の例、分かっている制限
- 実機で取った `events.jsonl`、`samples.jsonl`、`tracks.jsonl`、`recorder.json` の例。mcfleet の取り込みのテストに使うので、必須の `type` をすべて含める
