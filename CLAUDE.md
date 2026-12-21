# CLAUDE.md — quern

quern は、標準入力の JSON を SQL で読む CLI（Go）。今あるのは骨組みだけで、クエリはまだ動かない。

## 最初に読む

- task は furrow の board（private の [akira-toriyama/projects](https://github.com/akira-toriyama/projects)）にある。
  GitHub の issue は使わない。
- 設計の決定（SQL の範囲、出力の形、DuckDB と違えるときの決まり）は、epic `e-4y7n` と task `t-2wns` の本文に
  ある。この repo の `docs/` と CLAUDE.md へ写すのは `t-2wns`。写すまでは、実装の前に本文を読む。

## 配置（依存の向き: cmd → cli → version。version は repo の中の何も import しない）

- `cmd/quern/main.go` — `os.Exit(cli.Execute())` だけ。
- `internal/cli` — 引数、stream、exit code の契約。exit code は定数で、`quern --help` がその定数から出す。
- `internal/version` — build の版（ldflags で注入し、無ければ VCS の stamp）。

層の契約の正本は、各 package の冒頭の doc comment。

## 規約

- 確認は `sh scripts/check.sh`。CI との違いは、その冒頭のコメントにある。binary の確認は `scripts/smoke.sh` に
  足す。`check.sh` と `build.yml` の両方がそれを呼ぶ。
- 本体の依存は 0 を保つ（cgo も使わない）。`go.mod` に `require` を足さない。
- error は stderr に、payload だけを stdout に出す。
- テストは stdlib だけで書く（testify も `t.Parallel()` も使わない）。
- commit の規約は [CONTRIBUTING.md](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md) と
  `glyph.toml`。push の前に `glyph lint --range origin/main..HEAD` をかける。
- 先頭に `Canonical standard file managed by fleet-sync` とあるファイルは編集しない。hub の `.github` repo が
  上書きする。`build.yml` と `govulncheck.yml` はこの repo のもの。
