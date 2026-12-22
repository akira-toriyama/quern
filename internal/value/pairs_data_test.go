package value

// pairAnswers is what DuckDB 2.0.1 answers for every ordered pair of the
// operands in pairOperands: the type of coalesce(x, y), and the results of
// x = y and x < y, or the class of the error. Each string holds one answer
// per operand, in the order of pairOperands, between bars. TestPairs says
// which query gave each answer and runs it again when it is asked to.
var pairAnswers = []struct{ x, mix, eq, lt string }{
	{
		x:   "n",
		mix: "\"NULL\"|BOOLEAN|INTEGER|BIGINT|HUGEINT|UHUGEINT|BIGNUM|DOUBLE|DECIMAL(2,1)|VARCHAR|DATE|TIME|TIMESTAMP|TIMESTAMP WITH TIME ZONE|UUID|VARCHAR[]|STRUCT(a VARCHAR)|MAP(VARCHAR, VARCHAR)|JSON|INTEGER|VARCHAR|\"NULL\"",
		eq:  "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL",
		lt:  "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL",
	},
	{
		x:   "b",
		mix: "BOOLEAN|BOOLEAN|INTEGER|BIGINT|HUGEINT|UHUGEINT|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|INTEGER|BOOLEAN|BOOLEAN",
		eq:  "NULL|true|true|true|true|true|Conversion Error|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|NULL",
		lt:  "NULL|false|false|false|false|false|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "i4",
		mix: "INTEGER|INTEGER|INTEGER|BIGINT|HUGEINT|BIGINT|BIGNUM|DOUBLE|DECIMAL(11,1)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|INTEGER|INTEGER|INTEGER",
		eq:  "NULL|true|true|true|true|true|true|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|NULL",
		lt:  "NULL|false|false|false|false|false|false|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "i8",
		mix: "BIGINT|BIGINT|BIGINT|BIGINT|HUGEINT|HUGEINT|BIGNUM|DOUBLE|DECIMAL(20,1)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|BIGINT|BIGINT|BIGINT",
		eq:  "NULL|true|true|true|true|true|true|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|NULL",
		lt:  "NULL|false|false|false|false|false|false|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "i16",
		mix: "HUGEINT|HUGEINT|HUGEINT|HUGEINT|HUGEINT|DOUBLE|BIGNUM|DOUBLE|DECIMAL(38,1)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|HUGEINT|HUGEINT|HUGEINT",
		eq:  "NULL|true|true|true|true|true|true|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|NULL",
		lt:  "NULL|false|false|false|false|false|false|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "u16",
		mix: "UHUGEINT|UHUGEINT|BIGINT|HUGEINT|DOUBLE|UHUGEINT|BIGNUM|DOUBLE|DECIMAL(38,1)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|UHUGEINT|UHUGEINT|UHUGEINT",
		eq:  "NULL|true|true|true|true|true|true|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|NULL",
		lt:  "NULL|false|false|false|false|false|false|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "bn",
		mix: "BIGNUM|Binder Error|BIGNUM|BIGNUM|BIGNUM|BIGNUM|BIGNUM|DOUBLE|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|BIGNUM|BIGNUM|BIGNUM",
		eq:  "NULL|Conversion Error|true|true|true|true|true|false|Conversion Error|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|true|Conversion Error|NULL",
		lt:  "NULL|Binder Error|false|false|false|false|false|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|true|false|Conversion Error|NULL",
	},
	{
		x:   "f8",
		mix: "DOUBLE|Binder Error|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|DOUBLE|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|DOUBLE|DOUBLE|DOUBLE",
		eq:  "NULL|false|false|false|false|false|false|true|true|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|NULL",
		lt:  "NULL|Binder Error|false|false|false|false|false|false|false|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "d",
		mix: "DECIMAL(2,1)|Binder Error|DECIMAL(11,1)|DECIMAL(20,1)|DECIMAL(38,1)|DECIMAL(38,1)|Binder Error|DOUBLE|DECIMAL(2,1)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|DECIMAL(11,1)|DECIMAL(2,1)|DECIMAL(2,1)",
		eq:  "NULL|false|false|false|false|false|Conversion Error|true|true|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|NULL",
		lt:  "NULL|Binder Error|false|false|false|false|Binder Error|false|false|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "s",
		mix: "VARCHAR|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|VARCHAR|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|Binder Error|VARCHAR|VARCHAR",
		eq:  "NULL|true|true|true|true|true|true|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|true|false|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|true|Binder Error|true|NULL",
	},
	{
		x:   "dt",
		mix: "DATE|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|DATE|Binder Error|TIMESTAMP|TIMESTAMP WITH TIME ZONE|Binder Error|Binder Error|Binder Error|Binder Error|JSON|Binder Error|DATE|DATE",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|false|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "tm",
		mix: "TIME|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|TIME|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|Binder Error|TIME|TIME",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "ts",
		mix: "TIMESTAMP|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|TIMESTAMP|Binder Error|TIMESTAMP|TIMESTAMP WITH TIME ZONE|Binder Error|Binder Error|Binder Error|Binder Error|JSON|Binder Error|TIMESTAMP|TIMESTAMP",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|true|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|false|false|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "tz",
		mix: "TIMESTAMP WITH TIME ZONE|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|TIMESTAMP WITH TIME ZONE|Binder Error|TIMESTAMP WITH TIME ZONE|TIMESTAMP WITH TIME ZONE|Binder Error|Binder Error|Binder Error|Binder Error|JSON|Binder Error|TIMESTAMP WITH TIME ZONE|TIMESTAMP WITH TIME ZONE",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|true|false|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "u",
		mix: "UUID|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|UUID|Binder Error|Binder Error|Binder Error|JSON|Binder Error|UUID|UUID",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|Binder Error|Binder Error|true|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "l",
		mix: "VARCHAR[]|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|VARCHAR[]|Binder Error|Binder Error|JSON|Binder Error|VARCHAR[]|VARCHAR[]",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|Binder Error|true|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "st",
		mix: "STRUCT(a VARCHAR)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|STRUCT(a VARCHAR)|Binder Error|JSON|Binder Error|STRUCT(a VARCHAR)|STRUCT(a VARCHAR)",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|false|false|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|Binder Error|true|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "m",
		mix: "MAP(VARCHAR, VARCHAR)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|MAP(VARCHAR, VARCHAR)|JSON|Binder Error|MAP(VARCHAR, VARCHAR)|MAP(VARCHAR, VARCHAR)",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|true|false|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|false|false|Binder Error|Conversion Error|NULL",
	},
	{
		x:   "j",
		mix: "JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON|JSON",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|false|false|false|true|Conversion Error|Conversion Error|NULL",
		lt:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|false|false|true|false|Conversion Error|Conversion Error|NULL",
	},
	{
		x:   "1",
		mix: "INTEGER|INTEGER|INTEGER|BIGINT|HUGEINT|UHUGEINT|BIGNUM|DOUBLE|DECIMAL(11,1)|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|JSON|INTEGER|INTEGER|INTEGER",
		eq:  "NULL|true|true|true|true|true|true|false|false|true|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|Conversion Error|NULL",
		lt:  "NULL|false|false|false|false|false|false|true|true|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Binder Error|Conversion Error|false|Conversion Error|NULL",
	},
	{
		x:   "'x'",
		mix: "VARCHAR|BOOLEAN|INTEGER|BIGINT|HUGEINT|UHUGEINT|BIGNUM|DOUBLE|DECIMAL(2,1)|VARCHAR|DATE|TIME|TIMESTAMP|TIMESTAMP WITH TIME ZONE|UUID|VARCHAR[]|STRUCT(a VARCHAR)|MAP(VARCHAR, VARCHAR)|JSON|INTEGER|VARCHAR|VARCHAR",
		eq:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|true|NULL",
		lt:  "NULL|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|Conversion Error|false|NULL",
	},
	{
		x:   "null",
		mix: "\"NULL\"|BOOLEAN|INTEGER|BIGINT|HUGEINT|UHUGEINT|BIGNUM|DOUBLE|DECIMAL(2,1)|VARCHAR|DATE|TIME|TIMESTAMP|TIMESTAMP WITH TIME ZONE|UUID|VARCHAR[]|STRUCT(a VARCHAR)|MAP(VARCHAR, VARCHAR)|JSON|INTEGER|VARCHAR|\"NULL\"",
		eq:  "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL",
		lt:  "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL",
	},
}
