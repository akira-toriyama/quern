# CLAUDE.md — quern

quern は、標準入力の JSON を SQL で読む CLI（Go）。今動くのは 1 段目（絞り込みと表示）で、この build で動く範囲は
`quern --help` が言う。

## 最初に読む

- task は furrow の board（private の [akira-toriyama/projects](https://github.com/akira-toriyama/projects)）にある。
  GitHub の issue は使わない。
- 設計の決定（SQL の範囲、入力、出力、罠の既定、エラーの形）は [docs/design.md](docs/design.md) に、DuckDB と
  違う所の一覧は [docs/duckdb-differences.md](docs/duckdb-differences.md) にある。実装の前に両方を読む。

## 配置（依存の向き: cmd → cli → version。version は repo の中の何も import しない）

- `cmd/quern/main.go` — `os.Exit(cli.Execute())` だけ。
- `internal/cli` — 引数、stream、exit code の契約。exit code は定数で、`quern --help` がその定数から出す。
- `internal/version` — build の版（ldflags で注入し、無ければ VCS の stamp）。
- `build.sh` — checkout から `bin/quern` を作る。版は git から刻む。
- `flake.nix` — source からの `nix run`（版は `dev` と答える）と、道具の揃った `nix develop`。依存が 0 の間、
  `vendorHash` は `null`。
- `.github/workflows/release.yml` — main への push のたびに、glyph が次の版の番号と本文を commit から決めて、
  release の draft を書き直す。
- `.github/workflows/goreleaser.yml` と `.goreleaser.yaml` — draft が publish されると、GoReleaser が archive と
  `checksums.txt` を足し、provenance を付け、Homebrew の cask を push する。題と本文は glyph のものを残す。
- `scripts/check-release-artifacts.sh` — GoReleaser が作ったものの検査。`goreleaser.yml` と、pull request ごとに
  同じ設定を公開なしで流す `build.yml` の job `release-dryrun` が呼ぶ。

層の契約の正本は、各 package の冒頭の doc comment。

## DuckDB と違えるときの決まり

- **既定は DuckDB と同じ動き。迷ったら同じにする。** 違えてよいのは、あまりにも使いにくい所だけ。
- **違えるときは、必ず先にユーザーに相談する。** Claude が一人で決めない。答えが出るまでは DuckDB と同じに作る。
- 検討してよいのは、CLI か JSON の操作に特有の課題を解くときだけ。SQL の書き方を理由なく変えない。例: `WHERE` を
  `FILTER` にする理由は無い。
- 判断の物差しは、ROI が高いか、Claude Code が使いやすいか（エラーが親切か）。furrow と facet が出す JSON を
  Claude Code が操作しやすくなることは、それだけで高い ROI とみなす。ただし、違える理由を、出し手の名前を出さずに
  JSON の形だけで説明できるときだけ（例: 「どの行でも空の配列」）。quern は、どの出し手にも中立。
- **目標は、操作の 90〜95% がしやすいこと。** 残りは限界のままでよい。DuckDB の機能を一部だけやめる・変えることも選択肢だが、
  理由を書けるときだけにする。
- **限界を暗黙にしない。** quern は DB ではないので、限界があることは前提。`quern --help`、起きた回の stderr、
  [docs/limits.md](docs/limits.md) の 3 か所で知らせる。文面は、quern に何ができないかを主語つきで言い切ってから、
  この回に起きたことと、次に打つものを書く。
- ROI の根拠に使うもの: 過去の jq の式での頻度、DuckDB と SQL への不満の issue、失敗が黙って起きるか（黙って間違う方が、
  エラーで止まるより重い）、test を書いていて見えた不満。出力の形のように SQL の互換と関係しない所は、ROI だけで
  決めてよい。
- 違え方には add・stop・change の 3 種類がある（定義は `docs/duckdb-differences.md` の早見表の後）。add は軽い根拠で
  足りる。change は一番強い根拠が要り、「迷ったら同じ」が一番効く。
- 候補を見つけたら、task の本文の `## 見つけたもの` に、furrow か facet の JSON での例、DuckDB 2.0.1 の動き、変えた後の
  動きを並べて書く。lead がまとめてユーザーに相談する。
- ユーザーが決めた違いは、日付と理由を付けて `docs/duckdb-differences.md` に足す。突き合わせの test（`t-x4t9`）は、
  そこに無い違いを落とす。
- 合わせる版は 2.0.1 に固定する。パッチ版には、突き合わせの test が通ってから上げる。版を上げて DuckDB の動きが
  変わったら、追うか今のままにするかを相談する。次の LTS に移るときも相談する。

## 正解役の DuckDB

- 測定と test でだけ動かす。`sh scripts/duckdb.sh` が固定した版の binary を用意し、その path を stdout に出す。
- 渡す option は、script の冒頭のコメントに従う。特に `-json` を省くと、Claude Code の中では agent mode の表になる。
- 置いてよい場所は `~/.cache/quern/` の下だけ。入手元は DuckDB 公式の GitHub だけ。
- DuckDB のソース（tag `v2.0.1`）も同じ場所に取って読んでよい。ソースは実行しない。
- auto mode が取得か実行を止めたら、別の方法で通さずに、止められたことをユーザーに伝える。

## 公開の repo に書かないもの

この repo は public、中央 board は private。**board の中身（title や本文など）を、testdata・docs・pull request に
写さない。** 例と testdata の JSON は、作り物の値で書く。

## 規約

- 確認は `sh scripts/check.sh`。CI との違いは、その冒頭のコメントにある。binary の確認は `scripts/smoke.sh` に
  足す。`check.sh` と `build.yml` の両方がそれを呼ぶ。
- merge の前に `origin/main` を取り込み、`sh scripts/parity.sh` を流す。古い main との組み合わせで緑になった CI は、
  merge の後に job `parity` を赤にしうる。`go test ./...` は突き合わせを流さない（build tag `parity`）。
- SQL の動きを変えたら、`go run ./test/gen/run` も流す。入力と SQL を作って quern と DuckDB に流し、直すべき違いを
  数える。CI はまだ流さない。長く流す形と、作らない形の理由は、package `test/gen` の doc comment にある。
- release は、glyph が書いた draft を publish して切る。tag は手で push しない: tag だけでは binary が作られない。
- 本体の依存は 0 を保つ（cgo も使わない）。`go.mod` に `require` を足さない。
- error は stderr に、payload だけを stdout に出す。
- テストは stdlib だけで書く（testify も `t.Parallel()` も使わない）。
- commit の規約は [CONTRIBUTING.md](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md) と
  `glyph.toml`。push の前に `glyph lint --range origin/main..HEAD` をかける。
- 先頭に `Canonical standard file managed by fleet-sync` とあるファイルは編集しない。hub の `.github` repo が
  上書きする。`build.yml` と `govulncheck.yml` はこの repo のもの。
