-- DuckDB 2.0.1 runs all of these statements, so quern may call none of them sql-syntax:
-- TestParse_DuckDBRunsIt reads this file. A statement ends with a semicolon at the end of a line.
-- The command below exits 0 when DuckDB runs them all.
--
--   "$(sh scripts/duckdb.sh)" -no-init -json -bail < internal/parse/testdata/duckdb-runs.sql
--
create table stdin as select * from (values ('a', 'ready', 1, true, ['x', 'y'], {'tags': ['p'], 'w': 1}, timestamptz '2026-12-16 17:10:00+09'), ('b', 'done', 2, false, [], {'tags': [], 'w': 2}, timestamptz '2026-12-15 09:00:00+09')) t(id, lane, n, done, repos, facet, updated);
create table other(id varchar, n integer);
-- DuckDB reads a schema where quern reads a place in the input.
attach ':memory:' as stdin;
create schema stdin.data;
create table stdin.tasks as select 'a' as id;
create table stdin.data.items as select 'a' as id;
create table stdin."a-b" as select 'a' as id;

-- the first stage: names, stars and aliases
select id, lane from stdin;
SELECT id FROM stdin;
select * from stdin;
select stdin.* from stdin;
select *, id from stdin;
select id, * from stdin;
select id, lane, from stdin;
select all id from stdin;
select id as x, lane y, n "Z z", n `q` from stdin;
select id as select, lane as 'x y' from stdin;
select x: id, "y z": lane from stdin;
select id type, lane name, n value from stdin;
select "id", `lane` from stdin;
select stdin.id, stdin.facet.w, facet.tags[1], (facet).w, repos[-1], facet['w'] from stdin;
select t.id from stdin t;
select t.id from stdin as t where t.n = 1;
select stdin from stdin;
from stdin;
from stdin where n = 1;
from stdin select id where n = 1 order by id;
;; select id from stdin;;
select * exclude (id) from stdin;
select * exclude (id, "lane", 'n', stdin.done,), id from stdin;
select * exclude id from stdin;
select * exclude 'id', lane from stdin;
select stdin.* exclude lane from stdin;
select * except (id), * except lane from stdin;
from stdin select * exclude (id) where n = 1;
select id from stdin.tasks;
select t.id from stdin.data.items as t where t.id = 'a';
from stdin."a-b";
from STDIN . tasks order by id;

-- the first stage: literals and comments
select 'it''s', 1, 1.5, .5, 1e3, 1.5e-3, 1_000, true, FALSE, null, -1, - 1, $$it's$$, $q$a$$b$q$, n'x' from stdin;
select id -- a comment
  from stdin /* another /* inside */ one */ where n = 1;

-- the first stage: conditions
select id from stdin where lane = 'ready';
select id from stdin where lane == 'ready' and n != 1 or n <> 2;
select id from stdin where n < 1 or n <= 1 or n > 1 or n >= 1;
select id from stdin where n=1 and n>-1 and n<>-1;
select id from stdin where not lane = 'ready' and not (n = 1 or n = 2);
select id from stdin where lane in ('ready', 'done');
select id from stdin where lane not in ('ready', 'done',);
select id from stdin where lane is null or lane is not null or lane isnull or lane notnull or lane not null;
select id from stdin where done is unknown;
select id from stdin where lane is distinct from 'ready' and lane is not distinct from 'done';
select id from stdin where lane like 'r%' and lane not like '%\_%' escape '\';
select id from stdin where coalesce(lane, 'x') = 'ready';
select id from stdin where n = 1 is null;
select id from stdin where done = not done;
select id from stdin where done;
select id from stdin where facet.tags[1] = 'p' and facet.w in (1, 2);
select id = 'a' as is_a, n in (1) as one, not done as open from stdin;
select id from stdin where done is true or done is not true or done is false or done is not false;
select id from stdin where not n = 1 is true and done is true = true and done is distinct from false is not false;
select id from stdin where list_contains(repos, 'x') is not true or len(repos) = 0;
select id from stdin where lane in 'ready' or lane not in 'ready' or lane in 'ready' in (true);
select id from stdin where lane ilike 'R%' or lane not ilike 'R%' or lane ilike 'R$_%' escape '$';
select id from stdin where 'x' = any(repos) or 'x' == any (repos) or 'p' = any(facet.tags) or 'x' = any repos;
select id from stdin where not 'x' = any(repos) or 'x' = any(repos) is not true;
select id from stdin where done = 'x' = any(repos) or 'x' = any(repos) in (true) or n is null::varchar = any(repos);

-- the first stage: dates and casts
select cast(updated as date), cast(updated as timestamp), cast(n as varchar), try_cast(lane as date) from stdin;
select updated::date, updated::timestamp, updated::timestamptz, n::varchar, n::text, n::string from stdin;
select updated::timestamp with time zone, updated::timestamp without time zone, updated::"date" as day from stdin;
select lane::varchar::text date, repos[1]::text, facet.w::varchar, (n)::varchar as text from stdin;
select id from stdin where updated::date = '2026-12-16' and updated >= '2026-12-16'::timestamptz;
select id from stdin where n is null::varchar = 'true' or n in (1)::varchar = 'true';
select strptime('16/12/2026', '%d/%m/%Y'), try_strptime(lane, '%d/%m/%Y') from stdin;

-- the first stage: order and limit
select id from stdin order by id;
select id from stdin order by n desc, id asc;
select id from stdin order by n desc nulls last, id nulls first;
select id from stdin order by n descending, id ascending;
select id from stdin order by 1, facet.w, coalesce(n, 0);
select id from stdin limit 1;
select id from stdin limit 1 offset 1;
select id from stdin offset 1 limit 1;
select id from stdin offset 1 rows;
select id from stdin limit all;
select id from stdin where n = 1 order by id limit 1;

-- the second stage
select count(*) from stdin;
select lane, count(*) as n from stdin group by lane;
select lane, count(*) from stdin group by all order by all;
select count(distinct lane), sum(n), min(n), max(n), avg(n) from stdin;
select lane from stdin group by lane having count(*) > 0;
select distinct lane from stdin;
select distinct on (lane) id from stdin;
select count(*) filter (where done) from stdin;
select string_agg(id, ',' order by id) from stdin;

-- the third stage
select id, unnest(repos) as repo from stdin;
select id, repo from stdin, unnest(stdin.repos) u(repo);
select id, repo from stdin, unnest(stdin.repos) as u(repo);
select id, repo from stdin left join unnest(stdin.repos) u(repo) on true;
select id from stdin where 'x' in repos;
select id from stdin where n < 2 = any([true]);
select id from stdin where n is null = not n in (1) = any([true]);
select id from stdin where 'x' = some(repos) or 'x' <> all(repos) or 'x' = any(select id from other);
select id from stdin where repos.len() > 0 and repos.list_contains('x');
select repos[1:2], repos[:1], repos[1:] from stdin;
select list_filter(repos, lambda x: x = 'x') from stdin;
select [r for r in repos if r = 'x'] from stdin;
select repos && ['x'], repos @> ['x'], repos <@ ['x'] from stdin;

-- the fourth stage
select case when n = 1 then 'one' else 'more' end from stdin;
select case lane when 'ready' then 1 end as x from stdin;
select lower(lane), upper(lane), length(lane), lane || '!' from stdin;
select substring(lane, 1, 2), substring(lane from 1 for 2), left(lane, 1), right(lane, 1) from stdin;
select trim(lane), trim(both 'r' from lane), trim(leading from lane) from stdin;
select replace(lane, 'r', 'l'), position('e' in lane), nullif(lane, 'x'), if(done, 1, 2) from stdin;
select id from stdin where regexp_matches(lane, '^r') or lane ~ '^r' or lane !~ '^r';
select id from stdin where lane similar to 'r.*' or lane glob 'r*';
select id from stdin where lane ~~ 'r%' or lane !~~ 'r%';
select updated + interval '1 day', updated - interval 1 day, interval (n) days from stdin;
select extract(year from updated), date_trunc('day', updated) from stdin;
select id from stdin where updated >= date '2026-12-16' and updated < timestamp '2026-12-18 00:00:00';
select updated at time zone 'UTC' from stdin;
select current_date, now() from stdin;

-- other expressions
select n + 1, n - 1, n * 2, n / 2, n // 2, n % 2, n ^ 2, n ** 2, +n from stdin;
select @n, ~n, n & 1, n | 1, n << 1, n >> 1 from stdin;
select cast(n as varchar(3)), try_cast(lane as integer), n::int, 1.5::decimal(3, 1), repos::varchar[] from stdin;
select decimal(3, 1) '2.5', int '1', int[] '[1]', double precision '1.5', timestamp with time zone '2026-12-16' from stdin;
select id from stdin where n between 1 and 2 and n not between 3 and 4;
select id from stdin where n between 1 and 2 or n = 3;
select id from stdin where n in ();
select id from stdin where (n, id) = (1, 'a');
select {'a': n, 'b': id}, [n, 1], map {'a': n}, row(n, id), (n, id), array[n] from stdin;
select e'a\nb', x'41', b'101' from stdin;
select 'a'
  'b' from stdin;
select lane collate nocase from stdin;
select to_json(facet)->'w', to_json(facet)->>'w' from stdin;
select #1 from stdin;
select facet.* from stdin;
select columns('i.*') from stdin;
select * exclude (id) replace (n + 1 as n) from stdin;
select * replace (n + 1 as n) from stdin;
select * rename (id as key) from stdin;
select * like 'i%' from stdin;
select * as x from stdin;

-- subqueries, common table expressions and windows
select id from stdin where n = (select max(n) from stdin);
select id from stdin where id in (select id from other);
select id from stdin where exists (select 1) and not exists (from other);
select id from (select id from stdin);
select id from (from stdin) t;
with t as (select id from stdin) select id from t;
with recursive t(i) as (select 1 union all select i + 1 from t where i < 3) from t;
select id, row_number() over (order by n) from stdin;
select id, lag(id) over w from stdin window w as (order by n);
select id from stdin qualify row_number() over (partition by lane order by n) = 1;

-- joins, other tables and set operations
select s.id from stdin s join other o on s.id = o.id;
select s.id from stdin s left join other o using (id);
select stdin.id from stdin full outer join other on true;
select stdin.id from stdin cross join other;
select id from stdin natural join other;
select id from stdin semi join other using (id);
select id from stdin anti join other using (id);
select stdin.id from stdin, other;
select id from main.stdin;
select id from 'stdin';
select id from t: stdin;
select a from stdin t(a);
select id from stdin tablesample 50%;
select id from stdin using sample 1;
select * from range(3);
select * from (values (1), (2)) t(x);
select id from stdin union all select id from other;
select id from stdin except select id from other;
select 'a' as id union from (select id from stdin);
select id from stdin intersect select id from other;
select id from stdin limit 50%;
select id from stdin limit 50 percent;
select id from stdin fetch first 1 row only;
(select id from stdin);
select 1;
select id from stdin; select id from other;

-- other statements
stdin;
main.stdin;
1 + 1;
1, 2 as x;
not true;
1 is distinct from 2;
values (1), (2);
table stdin;
describe stdin;
desc stdin;
describe select id from stdin;
show tables;
summarize stdin;
pivot stdin on lane using count(*);
unpivot other on n into name k value v;
explain select id from stdin;
insert into other values ('a', 1);
insert into other select id, n from stdin;
update other set n = 2 where id = 'a';
delete from other where n = 2;
truncate other;
alter table other add column x integer;
drop table other;
set threads = 1;
reset threads;
pragma version;
begin transaction;
commit;
call range(3);
checkpoint;
vacuum;
analyze;
