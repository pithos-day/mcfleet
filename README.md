# mcfleet

複数の Minecraft Java Edition サーバーを、1台のマシンでまとめて作成・起動・管理する CLI。Linux で動く。
バニラと Paper に対応し、設定はプリセット（TOML）から作る。Paper では、プラグイン log4mc の記録からプレイヤーごとの集計や、サーバー同士の比較ができる。
詳しくは[ドキュメント](docs/README.md)を参照。

## インストール

必要なもの: Go 1.27.5 以上、サーバーの版に合う Java（26.4.1 なら Java 25 以上。`~/.jdks` と `/usr/lib/jvm` から探す）。

```sh
git clone https://github.com/pithos-day/mcfleet
cd mcfleet
make build
install -m 755 mcfleet ~/.local/bin/
```

## 使い方

```sh
mcfleet <コマンド> [オプション]
```

- `<対象>` には、サーバー名（複数可）、`--tag <タグ>`、`--all` のどれかを指定する
- 初回だけ、Minecraft の EULA に同意するかを尋ねる
- サーバーは `127.0.0.1` だけで待ち受ける
- 各コマンドのオプションは `mcfleet help` で表示する

| コマンド | 説明 |
|---|---|
| `create` / `clone` / `rename` / `remove` | サーバーを作る、複製する、名前を変える、削除する |
| `start` / `stop` / `restart` / `kill` | 起動、安全な停止、再起動、強制終了 |
| `list` / `info` / `logs` | 一覧、詳細、コンソールの記録 |
| `port` | 作成済みのサーバーのポートを変える |
| `exec` | サーバーにコマンドを送る |
| `tag add` / `remove` | タグを付ける、外す |
| `backup create` / `list` / `restore` / `remove` | ワールドのバックアップ |
| `preset list` / `show` / `validate` / `default` | プリセットの一覧、中身、検査、既定の選択。書き方は [docs/presets.md](docs/presets.md#プリセットの置き場所) |
| `preset import` / `save` / `diff` / `apply` | 既存のサーバーからの取り込み、保存、差分、再適用 |
| `version list` / `install` / `remove` | サーバー本体の管理 |
| `runs` / `players` / `events` | 起動回、プレイヤー、出来事の一覧。詳しくは [docs/records.md](docs/records.md#記録を取る) |
| `report` / `compare` | 集計表、群の比較。詳しくは [docs/records.md](docs/records.md#集計する) |
| `log export` / `rebuild` / `prune` | 記録の書き出し、集計用データの作り直し、古い記録の削除 |
| `doctor` | Java、ポート、メモリ、残ったプロセスやファイルの点検 |

例:

```sh
mcfleet create survival                             # 既定のプリセットで1台作る
mcfleet create lab --count 3 --tag exp              # lab-1〜lab-3 を作り、タグを付ける
mcfleet create main --port 25565                    # ポートを指定して作る
mcfleet start --tag exp                             # まとめて起動する
mcfleet exec --all -- time set day                  # 全部のサーバーにコマンドを送る
mcfleet preset import ~/minecraft mine --default    # 既存のサーバーの設定を既定にする
```

## 開発

```sh
# lint とテスト
make check
```

## ライセンス

MIT
