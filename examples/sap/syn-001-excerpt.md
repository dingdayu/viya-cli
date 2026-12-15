# Synthetic SAP excerpt (SYN-001)

This is a synthetic, non-clinical document for demonstrating the viya-cli
project, compute-plan, TFL, and review workflow. It contains no real study data.

- Protocol: SYN-001
- SAP version: 1.0
- Sections: 5.1, 5.2

## 5.1 Analysis populations and denominators

The synthetic analysis population consists of all subjects in the synthetic
analysis snapshot (`raw/visits_2026-01-01.csv`). The primary denominator is the
number of distinct `subject_id` values in that snapshot. No imputation is
performed for missing values.

## 5.2 TFL shells

- Table 14.1.1: Subject disposition by synthetic treatment group.
- Listing 14.1.2: Visit summary listing with one row per subject and visit.

The independent reviewer verifies the subject denominator and the delivered
table/listing cells against the synthetic shells in `examples/shells/`.
A generated ODS file is a deliverable candidate, not an approval.
