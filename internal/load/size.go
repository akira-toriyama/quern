package load

import (
	"fmt"

	"github.com/akira-toriyama/quern/internal/diag"
	"github.com/akira-toriyama/quern/internal/value"
)

// The memory that a query takes, in bytes. The text of the values alone does
// not say it: a number of one digit takes a hundred times its text. So
// store.size counts the text and adds these, and maxKept limits the sum.
// TestSize_IsTheMemory compares it with the heap.
const (
	// valueSize is a value.Value, at any depth.
	valueSize = 64
	// cellSize is a cell of a row, beside its value.
	cellSize = 24
	// rowSize is a row in the sheet and in the table.
	rowSize = 48
	// placeSize is a place, which each different key and the elements of each
	// array of a place make, with what is seen there.
	placeSize = 1000
)

// addPlace counts a place, and returns errTooLarge if that is one too many.
func (t *store) addPlace() error {
	t.size += placeSize
	if t.full() {
		return errTooLarge
	}
	return nil
}

func (rd *reader) checkSize() error {
	if rd.kept.full() {
		return errTooLarge
	}
	return nil
}

// checkTable adds what the table takes and the rows did not: a row has a value
// in every column and an object one in every field, also where the input has no
// key.
func (rd *reader) checkTable(places []*place, columns []value.Field, rows int) error {
	for _, p := range places {
		rd.kept.size += int64(rows-p.count()) * valueSize
	}
	if rd.kept.full() {
		return rd.outOfMemory(fmt.Sprintf("each of the %d rows has a place for all %d columns", rows, len(places)), "select fewer columns")
	}
	for i, p := range places {
		rd.kept.size += p.unfilled() * valueSize
		if rd.kept.full() {
			return rd.tooManyKeys(columns[i].Name)
		}
	}
	return nil
}

// count returns how many values the place has.
func (p *place) count() int {
	s := &p.seen
	return s.Nulls + s.Strings + s.Numbers + s.Booleans + s.Lists + s.Objects
}

// unfilled returns how many fields the structs at the place and inside it have
// without a key in the input.
func (p *place) unfilled() int64 {
	var n int64
	switch p.typ.Kind {
	case value.KindList:
		n = p.elem.unfilled()
	case value.KindStruct:
		for _, field := range p.fields {
			n += int64(p.seen.Objects-field.count()) + field.unfilled()
		}
	}
	return n
}

// tooLarge puts what the reader knows into errTooLarge, and returns any other
// error as it is.
func (rd *reader) tooLarge(err error) error {
	if err != errTooLarge {
		return err
	}
	sh := rd.sheet
	largest, name := int64(0), valuesColumn
	if sh.others == 0 || !rd.all { // or else the rows are the one column json, and the query uses it
		for col, size := range sh.size {
			if size > largest {
				largest, name = size, sh.names[col]
			}
		}
	}
	if largest == 0 {
		largest = rd.kept.size
	}
	name = sqlName(name)
	return rd.outOfMemory(fmt.Sprintf("it stopped at row %d, and %d%% of that is %s", len(sh.rows)+1, largest*100/rd.kept.size, name), "leave out "+name)
}

// tooManyKeys returns the error for a column whose objects have so many
// different keys that a place for each of them in each object is too much.
func (rd *reader) tooManyKeys(name string) error {
	name = sqlName(name)
	return rd.outOfMemory("the objects in "+name+" have too many different keys", "leave out "+name)
}

func (rd *reader) outOfMemory(why, next string) error {
	return diag.Errorf(diag.InputTooLarge, "quern cannot keep values that take more than %s of memory, and the columns that the query uses take more: %s", sizeText(rd.kept.limit), why).
		WithHint(next + ", filter the input before the pipe, or use DuckDB")
}

func sizeText(n int64) string {
	const gb = 1_000_000_000
	if n >= gb {
		return fmt.Sprintf("%.3g GB", float64(n)/gb)
	}
	return fmt.Sprintf("%d bytes", n)
}
