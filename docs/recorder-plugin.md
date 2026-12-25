# log4mc との取り決め

記録用プラグイン [log4mc](https://github.com/pithos-day/log4mc) に、mcfleet が何を渡し、記録をどう読むか。

log4mc は単体でも使える独立したプラグインで、設定と出力の仕様は log4mc 側の文書が正。

- [設定](https://github.com/pithos-day/log4mc/blob/main/docs/config.md): 設定ファイルの項目と既定値、ほかのツールからの渡し方
- [出力の形式](https://github.com/pithos-day/log4mc/blob/main/docs/output.md): ファイル、行の項目、出来事の種類、`recorder.json`、互換性
- [制限](https://github.com/pithos-day/log4mc/blob/main/docs/limits.md): サーバーの統計と数が合わない場合など

## 分担

| 担当 | すること |
|---|---|
| log4mc | ゲーム内の出来事と状態を、渡されたフォルダに JSONL で追記する |
| mcfleet | サーバーの起動、設定の受け渡し、JSONL の取り込み（SQLite）、集計、比較、表示 |

## 受け渡し

Paper のサーバーを起動するたびに、[ログ用プリセット](presets.md#ログ用プリセット)の内容で `recorder-config.json` を起動回のフォルダに作り、Java にシステムプロパティを付ける。

```
-Dlog4mc.config=/絶対パス/runs/<起動回 ID>/recorder-config.json
```

- `outputDir` は、起動回のフォルダにする。フォルダは mcfleet が先に作る。
- `serverId` と `runId` には、mcfleet の ID を入れる。
- `events.session` は、いつも `true` にする。集計に欠かせないため。
- プリセットの `java_args` で同じプロパティを指定すると、そちらを優先する。このとき、記録は起動回のフォルダに入らないことがある。
- 同じフォルダの `run.json`、`console.jsonl`、`recorder-config.json` は mcfleet のもので、log4mc は書き換えない。

## 記録の読み方

- `recorder.json` の `state` が `closed` でない起動回は、途中までの記録とみなす。
- `totals` はセッションの開始からの累計なので、各セッションの最後の1行だけを使う。
- `craft` には、かまどの取り出しと取引も入る。作成だけを数えるときは `via` で選ぶ。
- `tracks.jsonl` は集計に使わない。

## 新しい版に対応する

1. 公開された jar の中身が、そのタグのソースからビルドしたものと同じかを確かめる（`META-INF/MANIFEST.MF` は、ビルドした JDK の版で変わる）。
2. `internal/log4mc/log4mc.go` の `Releases` に、大きさと SHA-256 を足す。
3. `presets/server/paper.toml` の `log4mc` を新しい版にする。

## 動作確認の方法

開発中の jar をプリセットの `plugins` で指定すると、サーバーの作成時に `plugins/` へ入る。

```toml
# ~/.config/mcfleet/presets/server/recorder-dev.toml
loader = "paper"
version = "26.4.1"
memory = { min = "512M", max = "1G" }
plugins = ["/絶対パス/log4mc.jar"]

[properties]
level-type = "minecraft:flat"
view-distance = 4
online-mode = false
white-list = false
```

```
mcfleet create rec --preset recorder-dev
mcfleet start rec
mcfleet info rec                  # 記録の状態
mcfleet events rec -f
mcfleet exec rec -- kill Kai
mcfleet stop rec
mcfleet preset apply rec --yes    # jar をビルドし直した後に入れ直す。次の起動から効く
```

プレイヤー役には、`minecraft-automaton` の Bot の体が使える。LLM なしで参加だけできる。実行ファイルは開発中に置き換わるので、作業用のフォルダにコピーして使う。制御用ポートは 4960 以外にする。

```
body serve 127.0.0.1:<ポート> ~/ghq/github.com/pithos-day/minecraft-automaton/characters.json <制御用ポート>
```

同じマシンで `minecraft-automaton` の検証が動いていることがある。守ること:

- 自分が起動していない Java のプロセスを止めない。`pkill java` のような指定は使わない。
- ポート 25565、25602〜25604、4960 を使わない。
- `minecraft-automaton` のファイルを変更しない。そこでビルドもしない。
- 確認で起動したサーバーは、必ず自分で止める。
