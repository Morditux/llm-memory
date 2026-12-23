# Search and duplicate review benchmarks

Run the deterministic benchmarks from the repository root. Setup and data
generation are outside the timed loops. Use repeated runs on the same host
for comparisons.

```sh
go test -p 1 ./internal/hygiene ./internal/semantic ./internal/store \
  -run '^$' -bench 'Benchmark(DuplicateReview|CosineTopK|BucketIndex|SearchFTS)' \
  -benchtime=3x -benchmem
go test ./internal/semantic -run TestRetrievalCorpus -v
```

## Example measurements

Local Linux amd64 run on an Intel i5-9300H, Go 1.27.4. Each cell is the
mean of three iterations, rounded. These are illustrative microbenchmarks.
They exclude MCP transport, model inference and initialization.

| Operation | 1,000 | 10,000 | 100,000 |
| --- | ---: | ---: | ---: |
| SQLite FTS5, 10 results | 2.23 ms | 4.40 ms | 43.4 ms |
| Lexical duplicate review | 17.9 ms | 228 ms | 3.29 s |
| Exact cosine top 30 | 1.19 ms | 10.7 ms | 48.0 ms |
| Experimental bucket index, top 30 | 0.032 ms | 0.432 ms | 2.34 ms |
| Bucket index recall@30 | 3.7% | 7.0% | 5.7% |

The FTS query combines a frequent word with a term matching 1% of the
database. The lexical review uses seven-word synthetic records with shared
vocabulary and a repeated record every hundred entries. It excludes loading
the records, embeddings and the other hygiene checks.

Before prefix filtering, the 1,000-record lexical scan took 259 ms and
allocated 0.92 MB per operation. The filtered version allocated 2.13 MB,
trading memory for fewer comparisons. The prefix index orders words from
rare to common and verifies each candidate with the original Dice score.
The report retains the strongest pairs in batches and counts all matches.
Very similar inputs can still require quadratic work. Semantic review
still compares all same-dimension vector pairs to preserve semantic-only
matches. The lexical times do not predict that cost.

## Vector index evaluation

The exact scan ranks 256-dimensional float32 vectors already in memory.
On 100,000 vectors replacing a full sort with a bounded top 30 reduced
allocations from 8,942,920 to 480 bytes per query and time from 109 to
48 ms. Loading vectors from SQLite remains a separate cost.

The benchmark-only index uses eight pairwise coordinate comparisons,
probes nine nearby buckets and reranks the candidates exactly. Recall@30
measures overlap with exhaustive results for ten independent queries.
The synthetic vectors are uniformly random. The prototype loses too
many neighbors to enable by default. This finding applies to this
particular index and dataset. Evaluate other indexes on representative
embeddings, including build cost, filtering and updates, before deployment.

`TestRetrievalCorpus` uses five labeled memories and twelve French and
English queries with a deterministic fake embedder. It checks the first
hit and reports mean reciprocal rank at five. This is a regression check
for retrieval and fusion. Real model quality requires a separate labeled dataset.
