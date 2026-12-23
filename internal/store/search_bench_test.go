package store

import (
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkSearchFTS(b *testing.B) {
	for _, n := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			st, err := Open(b.Context(), filepath.Join(b.TempDir(), "bench.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = st.Close() })
			_, err = st.db.ExecContext(b.Context(), `WITH RECURSIVE seq(i) AS (
 SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<?)
 INSERT INTO memories(kind,content) SELECT 'fact', 'service' || (i%100) || 'x deployment ticket' || i FROM seq`, n)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				hits, err := st.Search(b.Context(), SearchQuery{Query: "deployment service12x", Limit: 10})
				if err != nil || len(hits) != 10 {
					b.Fatalf("search: %v (%d hits)", err, len(hits))
				}
			}
		})
	}
}
