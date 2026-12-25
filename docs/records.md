# 記録と集計

log4mc で取った記録を、見る、集計する、比べる方法。

## 記録を取る

組み込みのプリセット `paper` で作ったサーバーには、プラグイン log4mc が入り、起動するだけで記録が始まる。

```sh
mcfleet create lab --preset paper
```

自分のプリセットでは、`extends = "paper"` と書くか、[log4mc](presets.md#log4mc) の版を指定する。

記録する内容は、[ログ用プリセット](presets.md#ログ用プリセット)で選ぶ。`mcfleet info <サーバー名>` の「記録」に、記録中かどうかと行数が出る。jar が入っているのに記録が始まらないときは、起動時に警告する。バニラのサーバーでは、コンソールの記録だけが残る。

## 保存される場所

起動から停止までの1回分を「起動回」と呼び、`~/.local/share/mcfleet/servers/<サーバー名>/runs/<起動回 ID>/` に分けて保存する。

| ファイル | 内容 |
|---|---|
| `run.json` | 開始と終了、終わった理由、版、シード値、使った設定 |
| `console.jsonl` | コンソールの出力 |
| `events.jsonl` | 出来事 |
| `samples.jsonl` | 定期的に取った状態 |
| `tracks.jsonl` | 細かい動き。mcfleet は集計に使わない |
| `recorder.json` | log4mc の状態と、書けなかった行の数 |

集計用の `~/.local/share/mcfleet/index.sqlite` は、これらから作る。次に集計するコマンドを使ったときに、続きだけを取り込む。壊れたり消したりしても、`mcfleet log rebuild` で元どおりになる。

## 見る

```sh
mcfleet runs                                     # 起動回の一覧。記録の欠けも分かる
mcfleet players                                  # プレイヤーの一覧
mcfleet events lab -f                            # 出来事を追い続ける
mcfleet events lab --player Kai --type death --since 2h
mcfleet events lab --type server_load            # サーバーの負荷（TPS と MSPT）
```

`--since` と `--until` には、`2026-12-26`、`2026-12-26T01:30`、`2h`（2時間前）、`7d` の形で書ける。

一定の間隔で書かれる `totals`（累計）と `server_load`（負荷）は、`--type` で指定したときだけ表示する。

爆発で壊れたブロック（`blocks`）、死亡時に落とした物（`drops`）、参加したときの持ち物（`inventory`）は、種類ごとの数にまとめて表示する。位置やエンチャント、モブの個体の ID まで見るには `--json` を付ける。

## 目印と行動を書き込む

Bot を動かすプログラムなどから、参加しているプレイヤーの記録に書き込める（log4mc 0.3.0 以降）。

```sh
mcfleet exec lab -- log4mc activity Kai hunt     # 今している行動。終わったら hunt の代わりに - を渡す
mcfleet exec lab -- log4mc mark Kai plan_failed '{"goal":"iron_pickaxe"}'
```

行動を知らせている間は、その人の出来事と状態の行に `activity` が付くので、[独自の集計項目](presets.md#独自の集計項目)の `where` で行動ごとに集計できる。書き方の詳細は log4mc の[文書](https://github.com/pithos-day/log4mc/blob/main/docs/config.md#目印と行動を書き込む)を参照。

## 集計する

```sh
mcfleet report lab                               # プレイヤーごと
mcfleet report --tag exp --by server             # サーバーごと。run なら起動回ごと
mcfleet report lab --metric deaths,diamonds --per-hour --csv
```

| 項目 | 内容 |
|---|---|
| `play_time` | プレイ時間。`--json` と `--csv` では tick（20 で1秒） |
| `deaths` / `mob_kills` / `player_kills` | 死亡、モブの討伐、プレイヤーの討伐 |
| `blocks_broken` / `blocks_placed` | 壊した、置いたブロックの数 |
| `crafted` | 作った個数。かまどの取り出しと取引は含まない |
| `distance` | 移動距離。`--json` と `--csv` では cm |
| `damage_taken` / `damage_dealt` | ダメージ。ハート半分が 1 |
| `advancements` | 達成した進捗。レシピの解放は含まない |
| `health_avg` / `health_min` / `food_avg` / `food_min` | 体力と満腹度の平均と最小 |

- `--metric` を省くと、主な項目と[独自の集計項目](presets.md#独自の集計項目)を出す。`all` で全部。
- 記録を取っていない項目は、0 ではなく「記録なし」と出す。`*` の付いた値は、一部の起動回に記録がない。
- `--per-hour` は、回数と合計だけをプレイ時間1時間あたりに直す。平均、最小、最大は変えない。
- `--since` と `--until` は、起動回の開始時刻で選ぶ。起動回の途中では区切らない。

## 比較する

```sh
mcfleet compare 通常=tag:normal 難しい=tag:hard --per-hour
mcfleet compare lab-1 lab-2,lab-3
```

- 群は、サーバー名、`tag:<タグ>`、`run:<起動回 ID>` をカンマでつないで作る。
- 起動回1つ（参加者全員の合計）を1件として、件数、平均、標本標準偏差、最小、最大を出す。件数が1なら、標準偏差は出さない。
- 参加者のいない起動回と、記録のない起動回は除き、その数を表示する。
- 版、シード値、設定のうち、群の間で違うものを最後に表示する。
- 差が偶然かどうかの判定はしない。

## 書き出しと整理

```sh
mcfleet log export lab --format csv -o events.csv     # 出来事
mcfleet log export lab --kind samples --format json   # 1行に1件の JSON
mcfleet log prune lab --keep 20                       # 新しい20回分を残して削除
```

`log export` は、既にあるファイルには上書きしない。`log prune` は、消すものを示して確認する。最後の起動回と、動いている起動回は消さない。

## サーバーを消して、記録だけを残す

```sh
mcfleet remove --tag exp --keep-records
```

ワールドと設定を消し、起動回の記録を `~/.local/share/mcfleet/archives/<サーバー名>-<ID>/` に移す。使い捨てのサーバーで実験を繰り返しても、結果だけを貯められる。

- `runs`、`players`、`events`、`report`、`compare`、`log export` では、消す前と同じ名前とタグで選べる。同じ名前のサーバーを作り直したときは、両方の記録が対象になる。
- `logs` と `info`、`log prune` は使えない。コンソールの記録は、フォルダの中の `console.jsonl` に残る。
- 要らなくなった記録は、`archives/` の中のフォルダを消せば、集計からも消える。

## プライバシー

既定では、次のものを `console.jsonl` に書く前に伏せる。

- IP アドレス（`privacy.ip = true` で残す）
- チャットの本文（`events.chat = true` で残す）
- プレイヤーが打ったコマンドの引数。`/login` のようなパスワードが入りうるため

サーバー自身が書く `data/logs/` は対象外で、チャットとコマンドがそのまま残る。人に渡すときは中身を確かめる。
