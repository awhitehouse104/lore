# Recall evaluation

This directory is the deterministic quality fixture for `lore recall`: whether
a passage of text surfaces the right pages and sources, and whether recall
stays silent when the repository holds nothing relevant.

The corpus is synthetic and contains no personal knowledge. It reproduces the
shape that makes recall hard: compact current pages beside much longer,
multi-topic sources in which a relevant passage is surrounded by unrelated
notes. Some sources are integrated into pages, some are pure archive, and three
pages are superseded or archived. The unrelated notes were assembled from
templates, so their vocabulary is more repetitive than a real archive's.

## Run it

```bash
make eval-recall
go run ./cmd/lore-recall-eval --json
```

`go test ./eval/recall` reruns the suite and fails when any result, score, or
metric differs from `baseline.json`.

## Cases

Each case in `suite.yaml` has a cue, a category, relevant page and source IDs,
and a split:

- `dev` cases may guide tuning.
- `held_out` cases may only judge it. Do not choose a parameter by looking at
  them. The text report lists individual failures for `dev` alone.

Cases with no relevant documents are negative: both lanes should abstain.
`neg_unrelated` cues are off topic, `near_domain` cues reuse corpus vocabulary
for a question it cannot answer, and `scattered` cues combine words that occur
only in unrelated sentences. A source label means that the source has a passage
on the cue's subject.

Source hashes must match the exact body bytes, and every label must name a
current document; the runner checks both.

## Measurements

Page hit@1, hit@3, MRR, recall@3, recall@6, and positive cases that returned no
page (`zero`); source precision over all returned sources and mean source
recall; cases whose first page became right or wrong relative to v0.5
(`rank1 +/-`); and negative cases for which each lane abstained.

Every mechanism is measured alone, added to v0.5 and removed from the shipped
tuning. A mechanism that is implemented but not shipped appears as `shipped+`.

## Current result

| | v0.5 | shipped |
| --- | --- | --- |
| Held-out page hit@1 | 49/64 | 61/64 |
| Held-out page hit@3 | 50/64 | 62/64 |
| Held-out page recall@6 | 0.773 | 0.969 |
| Held-out source precision / recall | 0.857 / 0.491 | 0.950 / 0.623 |
| Held-out page abstention | 19/20 | 18/20 |
| Held-out source abstention | 14/20 | 19/20 |

- `rare_metadata`, admission on one rare title, alias, or summary term, is not
  shipped: it lost page abstentions and added no hit.
- `metadata_boost` is not shipped: added to the shipped tuning at 1.5, it changed
  no metric in either split.
- `stemming` accounts for every lost page abstention. Without it the shipped
  tuning abstains on all 40 negatives but finds 6 fewer pages.

The shipped tuning ranks every `dev` case first, so that split can no longer
separate better tunings. Add harder cases before tuning further. The suite is a
regression and design instrument, not an estimate of quality in a real
repository.

## Change the ranking

Run the ordinary command, study the `dev` table, then check the held-out table
once. When the change is intentional:

```bash
go run ./cmd/lore-recall-eval --write-baseline
go test ./eval/recall
```
