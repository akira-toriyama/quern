#!/bin/sh
# inputs.sh <empty directory> — build a fictional board in <directory> with the
# furrow on PATH, and write what its commands print into inputs/ beside this
# script. The note of each case names the command of its input.
#
# The board is made up: a bakery, its repos under acme/, and tasks and epics
# that hold a draft, empty lists, nulls, Japanese, quotes, a tab and line
# breaks. Never copy a real board here: this repository is public.
#
# The board is new on every run, so the ids are too. After a run, put the new
# ids into the programs and the SQL that name one (rows-where-in,
# two-inputs-semi-join), then run scripts/jq-cases.sh and scripts/sql-cases.sh.
#
# furrow-task.json and furrow-epic.json in testdata/schema are what
# `furrow schema task` and `furrow schema epic` print.
#
# The inputs in this directory are furrow v12's.
set -eu
DIR="${1:?usage: sh testdata/jq/furrow/inputs.sh <empty directory>}"
OUT="$(cd "$(dirname "$0")" && pwd)/inputs"
F="$(command -v furrow)"
mkdir -p "$DIR"
B="$(cd "$DIR" && pwd)"
[ -z "$(ls -A "$B")" ] || { echo "inputs.sh: $B is not empty" >&2; exit 1; }

# Nothing of this machine: no config of furrow or git, and no session.
export HOME="$B/home" XDG_CONFIG_HOME="$B/home/.config"
export FURROW_DIR="$B/shop/.furrow" GIT_CONFIG_GLOBAL="$B/gitconfig"
unset FURROW_BOARD FURROW_AS CLAUDE_CODE_SESSION_ID
mkdir -p "$HOME" "$B/shop"
printf '[user]\n\tname = baker\n\temail = baker@example.invalid\n[init]\n\tdefaultBranch = main\n' >"$GIT_CONFIG_GLOBAL"
git init -q --bare "$B/remote.git"
cd "$B/shop"
git init -q .
git remote add origin "$B/remote.git"
"$F" init >/dev/null 2>&1
"$F" config set due.timezone UTC >/dev/null
"$F" config set meta.season.type string >/dev/null
"$F" config set meta.owner.type string >/dev/null
git add -A
git commit -qm init
git push -qu origin main 2>/dev/null

q() { "$F" "$@" 2>/dev/null; }
id() { jq -r .id; }

MENU=$(q epic add 'spring menu' --goal '12 breads on the shelf' -l menu --meta season=spring --meta 'owner=Ann "Crumb" Lee' --json | id)
FAIR=$(q epic add '春のパン祭り' --goal '来客 300 人' -l event --anchor 2027-04-03 --json | id)
PARK=$(q epic add 'someday' --lane standing --json | id)
OVEN=$(q epic add 'old oven' --goal 'the oven is sold' --json | id)
REQ=$(q epic add 'wishes' --lane standing --json | id)
q epic set "$MENU" --successor "$FAIR" >/dev/null
q epic move "$MENU" active >/dev/null

cat >"$B/batch.ndjson" <<EOF
{"key":"dough","title":"Fix the \"sticky\" dough recipe","lane":"done","value":5,"effort":2,"labels":["recipe","kitchen"],"repos":["acme/bakery"],"epic":"$MENU","refs":["recipes/dough.md:12"],"checklist":[{"text":"weigh the flour","done":true},{"text":"note the water","done":true}],"body":"# Fix the \"sticky\" dough recipe\n\nThe dough is sticky.\n\n## Measured\n\nwater\t68%\nflour\t100%\n"}
{"key":"rye","title":"Bake a rye loaf","lane":"ready","value":4,"effort":2,"labels":["recipe"],"repos":["acme/bakery"],"epic":"$MENU","deps":["dough"],"checklist":["buy rye flour","bake\tone loaf"],"body":"# Bake a rye loaf\n\nUse the dough from [[dough]].\n\n## Plan\n\n- mix the dough\n- rest it\n"}
{"key":"sign","title":"Paint the shop sign","lane":"backlog","value":2,"effort":3,"labels":["design/print"],"repos":["acme/shop-site"],"epic":"$FAIR","refs":["https://example.com/sign?a=1&b=2"]}
{"key":"page","title":"特設ページを作る — 開店 9 時","lane":"backlog","value":3,"effort":3,"labels":["design/print","web"],"repos":["acme/bakery","acme/shop-site"],"epic":"$FAIR","deps":["sign"],"due":"2027-03-20","follows":"$FAIR"}
{"key":"clean","title":"Clean the oven","lane":"ready","value":3,"effort":1,"labels":["kitchen"],"repos":["acme/bakery"],"unfiled":true,"due":"2026-11-30","repeat":"FREQ=WEEKLY;BYDAY=MO"}
{"key":"sell","title":"Sell the old oven","lane":"done","value":2,"effort":4,"labels":[],"repos":["acme/oven"],"epic":"$OVEN"}
{"key":"price","title":"Ask for a price list","lane":"waiting","value":1,"labels":[],"repos":["acme/shop-site"],"epic":"$REQ","refs":["https://example.com/issues/7"]}
{"key":"idea","title":"A bread that sings","lane":"inbox","labels":[],"draft":true,"unfiled":true}
{"key":"glaze","title":"Try a honey glaze on the rye loaf","lane":"in-progress","value":3,"effort":2,"labels":["recipe","kitchen"],"repos":["acme/bakery"],"epic":"$MENU"}
{"key":"radio","title":"Fix the kitchen radio","lane":"icebox","value":1,"effort":1,"labels":[],"repos":["acme/bakery"],"epic":"$PARK"}
EOF
q add --batch "$B/batch.ndjson" --json >"$B/added.json"
k() { jq -r --arg k "$1" '.[] | select(.key == $k) | .id' "$B/added.json"; }

# Spread the stamps: a board made in one second has no order in time. Only a
# board made to be thrown away is edited by hand.
stamp() { # stamp <key> <created> <updated> [<closed>]
  f="$FURROW_DIR/tasks/$(k "$1").json"
  jq --arg c "$2" --arg u "$3" --arg x "${4:-}" \
    '.created = $c | .updated = $u | if $x != "" then .closed = $x else . end' "$f" >"$B/stamp.json"
  cat "$B/stamp.json" >"$f"
}
stamp dough 2026-10-02T08:15:00Z 2026-11-20T17:40:12Z 2026-11-20T17:40:12Z
stamp rye 2026-10-02T08:16:00Z 2026-12-01T09:00:00Z
stamp sign 2026-10-20T10:00:00Z 2026-10-20T10:00:00Z
stamp page 2026-10-21T10:00:00Z 2026-12-05T11:30:45.5Z
stamp clean 2026-11-01T06:00:00Z 2026-11-23T06:00:00Z
stamp sell 2026-09-01T12:00:00Z 2026-10-10T12:00:00Z 2026-10-10T12:00:00Z
stamp price 2026-11-05T09:00:00Z 2026-11-05T09:00:00Z
stamp idea 2026-12-10T22:00:00Z 2026-12-10T22:00:00Z
stamp glaze 2026-11-25T07:00:00Z 2026-12-12T07:30:00Z
stamp radio 2026-10-30T15:00:00Z 2026-10-30T15:00:00Z

# The reads, then the writes, whose output depends on the reads before them.
q epic "done" "$OVEN" --json >/dev/null
q ls --all --all-repos --json >"$OUT/ls.json"
q ls --all-repos -q 'title:nothing-like-this' --json >"$OUT/ls-empty.json"
q epic ls --all --all-repos --json >"$OUT/epic-ls.json"
q show "$(k rye)" --json >"$OUT/show.json"
q epic show "$MENU" --json >"$OUT/epic-show.json"
q search dough --all-repos --all-matches --json >"$OUT/search.json"
q epic search oven --all-repos --all-matches --json >"$OUT/epic-search.json"
q stats --all-repos --since 2026-11-01 --json >"$OUT/stats.json"
q revisit --all-repos --json >"$OUT/revisit.json"
q next --all-repos --json >"$OUT/next.json"
q brief --all-repos --json >"$OUT/brief.json"
q doctor --json >"$OUT/doctor.json" || true
q lint --json >"$OUT/lint.json" || true
q vocab error-kinds --json >"$OUT/vocab-error-kinds.json"
"$F" epic show o --json 2>"$OUT/error.json" >/dev/null || true
q sync --json >"$OUT/sync.json"
q note "$(k glaze)" 'The glaze burns at 220 degrees.' --json >"$OUT/note.json"
q set "$(k rye)" --value 5 --json >"$OUT/set.json"
q set -q 'label:kitchen lane:ready,in-progress' --value 2 --json >"$OUT/set-preview.json"
q "done" "$(k clean)" --json >"$OUT/done-repeat.json"
q add 'Order more salt' -r acme/bakery -l kitchen --unfiled --json >"$OUT/add.json"
echo "inputs.sh: wrote the inputs into $OUT"
echo "inputs.sh: epics $MENU (spring menu) $FAIR (春のパン祭り) $PARK (someday) $OVEN (old oven) $REQ (wishes)"
