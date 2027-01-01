# CLAUDE.md — quern

quern は、標準入力の JSON を SQL で読む CLI（Go）。動く SQL の範囲は `quern --help` が言う。SQL を足したら、help の
その部分（`internal/cli/syntax.go`）も同じ pull request で直す。関数と cast の型の一覧は、コードから作られる。

## 最初に読む

- task は furrow の board（private の [akira-toriyama/projects](https://github.com/akira-toriyama/projects)）にある。
  GitHub の issue は使わない。
- 設計の決定（SQL の範囲、入力、出力、罠の既定、エラーの形）は [docs/design.md](docs/design.md) に、DuckDB と
  違う所の一覧は [docs/duckdb-differences.md](docs/duckdb-differences.md) にある。実装の前に両方を読む。

## 配置

依存の向きは cmd → cli → quern → 段（`parse`・`load`・`bind`・`exec`・`render`）→ 部品（`ast`・`plan`・`fn` など）→
`value` → `diag`・`keyword`。**段どうしは import しない。** 段の間で渡すのは、`ast`・`plan`・`value` の値だけ。`cli` が
`parse` と `fn` を import するのは、help に型と関数の一覧を出すため。

- `cmd/quern/main.go` — `os.Exit(cli.Execute())` だけ。
- `internal/cli` — 引数、stream、exit code の契約、help。exit code は定数で、`quern --help` がその定数から出す。
- `quern.go` — library の入口。段をつなぐだけで、process のこと（引数、環境変数、exit code）を知らない。
- `suggest.go` — エラーの `hint` の SQL を、出す前に `parse` と `bind` に通す。そこで止まる hint は出さず、止まった
  理由を文に続ける。行は流さない。段どうしは import しないので、全部の段を呼べるここに置く。
- 段: `parse` は SQL を構文木（`ast`）にする。`load` は JSON を読み、型を決める。`bind` は名前と型を解決して `plan` を
  作る。`exec` は `plan` を行に流し、知らせを出す。`render` は結果を TSV か JSON にする。
- 部品: `fn` は関数の表、`value` は型と値、`diag` はエラーと知らせの種類、`hint` は近い名前と値の候補、`keyword` は
  DuckDB の予約語。
- `internal/describe` — `--describe` の一覧を作る部品。`quern.go` の `Describe` がつなぐ。
- `internal/jsonschema` — `--schema` の部品。まだ CLI につないでいない。
- `internal/version` — build の版（ldflags で注入する。無ければ、checkout の build は VCS の stamp、
  `go install` の build は module の版）。
- `test/` — DuckDB との突き合わせ。事例は `testdata/` にある。
- `build.sh` — checkout から `bin/quern` を作る。版は git から刻む。
- `flake.nix` — source からの `nix run`（版は `dev` と答える）と、道具の揃った `nix develop`。依存が 0 の間、
  `vendorHash` は `null`。
- `.github/workflows/release.yml` — main への push のたびに、glyph が次の版の番号と本文を commit から決めて、
  release の draft を書き直す。続く job が、hub の action `go-release` で、その版の file を 6 個（archive 4、
  `checksums.txt`、cask の `quern.rb`）作って検査し、provenance を付けて draft に付ける。GoReleaser の設定と版は
  action にあり、この repo には無い。`build.yml` の job `release-dryrun` は、同じ action で pull request ごとに
  snapshot を作って検査し、何も書かない。
- `.github/workflows/update-tap.yml` — draft が publish されると、hub の reusable workflow が release の `quern.rb`
  を Homebrew の tap に書く。

層の契約の正本は、各 package の冒頭の doc comment。

## DuckDB と違えるときの決まり

- **守る順番**（ぶつかったら上が勝つ）: (1) 間違った答えを黙って出さない、(2) quern が読む SQL は DuckDB と同じ答えに
  なる、(3) エラーは、できないこと・この回に起きたこと・次に打つものを言う。読むだけの道具でいること（書き込み、network、
  設定ファイル、依存を持たない）は、順番の外で、いつも守る。方針の全体は [docs/design.md](docs/design.md) にある。
- **既定は DuckDB と同じ動き。迷ったら同じにする。** 違えてよいのは、あまりにも使いにくい所だけ。
- **間違えやすい書き方をエラーで止めるのは、次の 3 つがそろうときだけ**: SQL と列の型だけで分かる（行の値を見ない）、
  そう書く人がまずいない、直し方が 1 つに決まる。行の値を見て初めて分かるものは、DuckDB と同じ答えを返す。そのうち
  stderr の warning で知らせるのは、答えを間違えさせやすいものだけで、種類は `docs/design.md` の Warnings の表に
  閉じている。ほかは `docs/limits.md` にだけ書く。3 つがそろっても、「止める」は案の既定で、決まるまでは DuckDB と
  同じに作る。
- **違えるかどうかは、ユーザーが 2026-12-31 に定めた決め方で決める。** 一貫していて質の高い方
  （決まりが書き方や場所で変わらない方）を選ぶ。負債は 0 にする: 直す方が正しいなら、v0.x の間の破壊的変更もしてよい。
  Claude Code が使いやすいこと（黙って間違えない、エラーと hint で次に打つ SQL が分かる、決まりが短く予想できる）を
  重く見る。この決め方で決められない候補は、先にユーザーに相談し、答えが出るまでは DuckDB と同じに作る。
  例外: 人がまず書かない形で、失敗する変換が片方だけを止め、両方が答えるときは同じ行になるものは、相談せずに一覧に
  足す（ユーザー、2026-12-26。`docs/duckdb-differences.md` の冒頭）。行の違う答えになるものは、例外に入らない。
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
  動きを並べて書く。上の決め方で決められる候補は、lead が決めて一覧に足し、ユーザーに報告する。決められない候補は、
  lead がまとめてユーザーに相談する。
- 決めた違いは、ユーザーが決めたものも決め方で決めたものも、日付と理由を付けて `docs/duckdb-differences.md` に足す。
  突き合わせの test（`sh scripts/parity.sh`）は、そこに無い違いを落とす。早見表の Why には、理由の種類（4 つの語は
  早見表の後）と、それで何が良くなるかを 1 行で書く。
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
- push の前に lint だけを見るなら `sh scripts/lint.sh`。golangci-lint の版は `build.yml` の
  `golangci-lint-version` だけに書く。CI も同じ行を使う。
- GoReleaser の設定と版は、hub の action `go-release` にだけある。release の build は手元では流さない。
  pull request の job `release-dryrun` が流す。上げ方は hub の
  [docs/go-release.md](https://github.com/akira-toriyama/.github/blob/main/docs/go-release.md) の「Raise GoReleaser」。
- merge の前に `origin/main` を取り込み、`sh scripts/parity.sh` を流す。古い main との組み合わせで緑になった CI は、
  merge の後に job `parity` を赤にしうる。`go test ./...` は突き合わせを流さない（build tag `parity`）。
- SQL の動きを変えたら、`go run ./test/gen/run -n 100000 -seed <数>` も流す。入力と SQL を作って quern と DuckDB に
  流し、直すべき違いを数える。`scripts/parity.sh` と CI が流すのは、seed 1 の 5,000 件だけ。数の読み方と、作らない形の
  理由は、package `test/gen` の doc comment にある。
- 手で書いた query の一覧を DuckDB と比べるときは、`oracle.Run` を 1 本ずつ呼ぶ test を書かずに、
  `go run ./test/gen/run -queries <一覧>` で流す。生成器と同じ分類で数え、違った query を出す。一覧の形は、package
  `test/gen` の doc comment の「A list of queries」にある。生成器の事例の SQL を変えて流すときも、一覧の行に
  `"case": "<seed>/<番号>"` と変えた SQL を書いて同じに流す（同じ doc comment の「A case with another SQL」）。
- release は、`main` への push のたびに `release.yml` が作り直す draft を publish して切る。
  tag は手で push しない: tag は publish のときに GitHub が作り、tag だけでは file が作られない。
  確かめ方と publish の手順の正本は、hub の
  [docs/go-release.md](https://github.com/akira-toriyama/.github/blob/main/docs/go-release.md)。
- 機能（`^`）か破壊的変更（`!`）の commit を含む draft は、段の計画どおりに、その段の release としてだけ publish
  する。0.x の間は、どちらの commit も minor を上げる。段と、段ごとの版は
  [docs/design.md](docs/design.md#the-range-of-sql) にある。版を上げる commit が fix（`~`）だけの draft は、
  誰が publish してもよい。
- v1.0.0（`%` の commit が draft をそこへ上げる）は、持ち主の明示の指示があるまで publish しない。`%` の commit も、
  持ち主の明示の指示があるまで `main` に入れない。入ると、その後の draft がどれも v1.0.0 になり、v0.x を出せなく
  なる。revert しても戻らない: glyph は、revert された commit も数え続ける（`glyph.toml` の `[[patterns]]`）。
  `glyph.toml` の最初の `[[patterns]]` が、`%` の commit とその revert を unlandable にして、CI の commit の check で
  止める。v1.0.0 を出すときは、その pattern を外す pull request から始める。
- 本体の依存は 0 を保つ（cgo も使わない）。`go.mod` に `require` を足さない。
- error は stderr に、payload だけを stdout に出す。
- テストは stdlib だけで書く（testify も `t.Parallel()` も使わない）。
- commit の規約は [CONTRIBUTING.md](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md) と
  `glyph.toml`。push の前に `glyph lint --range origin/main..HEAD` をかける。
- hub の `.github` repo の fleet-sync が配るファイルは編集しない。次の実行で上書きされる。一覧は
  [fleet-sync.yml](https://github.com/akira-toriyama/.github/blob/main/.github/workflows/fleet-sync.yml) の `MANIFEST=` の
  行にあり、ほかに `.github/dependabot.yml` も配る。workflow のうち `build.yml`・`govulncheck.yml`・`release.yml`・
  `update-tap.yml` は、この repo のもの。
