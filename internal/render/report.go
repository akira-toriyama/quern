package render

import "github.com/akira-toriyama/quern/internal/value"

// Report is what Render did to the values that the text does not say.
type Report struct {
	// Clipped are the cells that Format.Short cut.
	Clipped Cells
}

// Cells counts cells and says where they are.
type Cells struct {
	Count int
	// Columns names each column that has one, in the order of the table.
	Columns []string
}

// tally counts cells by column.
type tally []int

func (t tally) cells(columns []value.Field) Cells {
	var c Cells
	for col, n := range t {
		if n > 0 {
			c.Count += n
			c.Columns = append(c.Columns, columns[col].Name)
		}
	}
	return c
}
