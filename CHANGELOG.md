# Changelog

このプロジェクトの主な変更を記録する。形式は [Keep a Changelog](https://keepachangelog.com/ja/1.1.0/) に、バージョンは [Semantic Versioning](https://semver.org/lang/ja/) に従う。1.0.0 になるまでは、マイナーバージョンが上がるときに互換性のない変更が入ることがある。

## [0.3.0] - 2026-12-26

### Added

- `remove --keep-records` で、起動回の記録を残してサーバーを削除できる。残した記録は、`report` や `compare` などで、削除する前と同じ名前とタグで使える。
- `exec` で log4mc の `mark` と `activity` を送ると、プレイヤーの記録に目印と行動を書き込める。書き込めなかったときは、失敗として扱う。

### Changed

- `paper` プリセットで入れる log4mc を 0.3.0 に更新。作成済みのサーバーには `preset apply` で入れる。
  - 途中でやめた採掘（`block_break_abort`）、モブに狙われた時（`mob_target`）、ステータス効果（`effect`）、ゲームモードの変更（`gamemode_change`）、テレポート（`teleport`）、サーバーの負荷（`server_load`）、参加したときの持ち物、周りの時刻と天気と明るさ（`environment`）も記録する。ログ用プリセットの `events`、`load`、`samples` でオフにできる。
  - スペクテイターの行動や動きは、既定で記録しなくなる。これまでどおり記録するには、ログ用プリセットに `spectators = true` と書く。
- `events` は、`server_load` を `--type` で指定したときだけ表示する。参加したときの持ち物は、種類ごとの数にまとめる。

### Fixed

- 出来事の種類に対応する前の起動回を集計すると、その種類の項目が「記録なし」ではなく 0 になっていたのを直した。
- GitHub の tarball や zip からビルドしたときも、`mcfleet --version` で版を表示する。

## [0.2.0] - 2026-12-26

### Added

- 組み込みのプリセット `paper-vanilla` を追加。Paper がバニラから変えている挙動を、設定できる範囲で元に戻す（Paper 26.4 以降）。詳しくは [docs/presets.md](https://github.com/pithos-day/mcfleet/blob/v0.2.0/docs/presets.md#paper-vanilla)
- `mcfleet --version` で、mcfleet の版を表示する。
- サーバーのポートを指定できる。`create` と `clone` では `--port`、作成済みのサーバーでは `mcfleet port <名前> <番号>` を使う。

### Changed

- `paper` プリセットで入れる log4mc を 0.2.0 に更新。爆発（`explosion`）、延焼（`block_burn`）、モブに壊されたブロック（`entity_block_break`）と、死亡時に落とした物（`death` の `drops`）も記録する。増えた3種類は、ログ用プリセットの `events` でオフにできる。作成済みのサーバーには `preset apply` で入れる。
- `events` は、爆発で壊れたブロックと死亡時に落とした物を、種類ごとの数にまとめて表示する。`--json` では元のまま出す。

## [0.1.0] - 2026-12-26

最初のリリース。Linux で動く。Minecraft 26.4.1 のバニラと Paper（ビルド 90）で動作を確認した。

### Added

- **サーバーの管理:** 複数のサーバーをまとめて作成、起動、停止、複製、削除できる。サーバー本体の取得、ポートの割り当て、Java の選択は自動で行う。対象は名前、タグ、`--all` で選べる。
- **監視:** サーバーごとの監視プロセスが、端末を閉じてもサーバーを動かし続ける。異常終了を検知し、設定すれば自動で再起動する。起動する前に、メモリが足りるかを確かめる。
- **コマンドとログ:** `exec` で複数のサーバーにコマンドを送り、`logs` でコンソールの記録を追える。
- **バックアップ:** サーバーを動かしたままワールドのバックアップを取り、復元できる。復元の前に、今のワールドを退避する。
- **プリセット:** 版、メモリ、`server.properties`、ゲームルール、プラグインなどを TOML で書いて使い回せる。継承、既存のサーバーからの取り込み、作成済みのサーバーへの再適用ができる。組み込みは `default`（バニラ）と `paper`。詳しくは [docs/presets.md](https://github.com/pithos-day/mcfleet/blob/v0.1.0/docs/presets.md)
- **プレイの記録:** `paper` プリセットでは、記録用プラグイン [log4mc](https://github.com/pithos-day/log4mc) 0.1.0 を自動で取得する。jar は、登録済みの SHA-256 と一致するときだけ使う。
- **集計:** 起動回、プレイヤー、出来事の一覧（`runs`、`players`、`events`）、集計表（`report`）、群の比較（`compare`）、CSV と JSON への書き出し（`log export`）ができる。独自の集計項目も定義できる。詳しくは [docs/records.md](https://github.com/pithos-day/mcfleet/blob/v0.1.0/docs/records.md)
- **プライバシー:** コンソールの記録では、IP アドレス、チャットの本文、プレイヤーが打ったコマンドの引数を既定で伏せる。サーバー自身が書く `data/logs/` は対象外。
- **点検:** `doctor` で、Java、ポート、メモリ、残ったプロセスやファイルを調べられる。

[0.3.0]: https://github.com/pithos-day/mcfleet/releases/tag/v0.3.0
[0.2.0]: https://github.com/pithos-day/mcfleet/releases/tag/v0.2.0
[0.1.0]: https://github.com/pithos-day/mcfleet/releases/tag/v0.1.0
