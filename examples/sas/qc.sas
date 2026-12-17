/* Independent synthetic check for the single-file workflow example.
 *
 * This program does not trust the upstream analysis table. It reads the
 * project-declared raw CSV/XLSX snapshots and the structured cells produced
 * alongside the ODS files, then checks:
 *   - 4 distinct subjects and 8 visit rows from the raw visit snapshot
 *     (SAP 5.1);
 *   - the listing cells match the raw snapshot row-for-row in sorted order,
 *     preserving missing values;
 *   - the table group denominators recomputed from raw demographics match the
 *     produced table cells.
 *
 * Tampering one denominator, one visit value, or one missing value makes the
 * corresponding mismatch count non-zero and emits a SAS ERROR. The program
 * always writes qc-result.csv with the overall PASS/FAIL conclusion (PASS only
 * when every check succeeds) to the CLI-managed output path.
 *
 * Automatic checks cover these counts and structured cells only. Human review
 * is still required for SAP interpretation, ODS layout, and final approval. */
options nosource nonotes;

proc import datafile="&VIYA_INPUT_RAW_VISITS"
  out=work.raw_visits dbms=csv replace;
  getnames=yes;
run;

proc import datafile="&VIYA_INPUT_RAW_DEMOGRAPHICS"
  out=work.raw_demographics dbms=xlsx replace;
  getnames=yes;
run;

proc import datafile="&VIYA_INPUT_LISTING_CELLS"
  out=work.listing_cells dbms=csv replace;
  getnames=yes;
run;

proc import datafile="&VIYA_INPUT_TABLE_CELLS"
  out=work.table_cells dbms=csv replace;
  getnames=yes;
run;

proc sort data=work.raw_visits out=work.raw_sorted;
  by subject_id visit;
run;
proc sort data=work.listing_cells out=work.listing_sorted;
  by subject_id visit;
run;
proc sort data=work.table_cells out=work.table_sorted;
  by treatment;
run;

proc sql;
  create table work.expected_table as
  select treatment, count(distinct subject_id) as n
  from work.raw_demographics
  where not missing(subject_id)
  group by treatment
  order by treatment;
quit;

proc sql noprint;
  select count(distinct subject_id) into :raw_subjects trimmed from work.raw_sorted;
  select count(*) into :raw_visits_count trimmed from work.raw_sorted;
  select count(*) into :listing_count trimmed from work.listing_sorted;
  select count(*) into :raw_demo_subjects trimmed from work.raw_demographics;
  select count(*) into :table_count trimmed from work.table_sorted;
  select count(*) into :table_expected_count trimmed from work.expected_table;
  select count(*) into :listing_mismatch trimmed
  from (
    select subject_id, visit, value from work.raw_sorted
    except
    select subject_id, visit, value from work.listing_sorted
    union all
    select subject_id, visit, value from work.listing_sorted
    except
    select subject_id, visit, value from work.raw_sorted
  );
  select count(*) into :table_mismatch trimmed
  from (
    select treatment, n from work.expected_table
    except
    select treatment, n from work.table_sorted
    union all
    select treatment, n from work.table_sorted
    except
    select treatment, n from work.expected_table
  );
quit;

%let expected_subjects=4;
%let expected_visits=8;

%let table_exists = %sysfunc(fileexist("&VIYA_INPUT_TABLE"));
%let listing_exists = %sysfunc(fileexist("&VIYA_INPUT_LISTING"));
%let qc_status = PASS;

data _null_;
  if &raw_subjects ne &expected_subjects
     or &raw_demo_subjects ne &expected_subjects
     or &raw_visits_count ne &expected_visits
     or &listing_count ne &expected_visits
     or &listing_mismatch ne 0
     or &table_count ne &table_expected_count
     or &table_mismatch ne 0
     or &table_exists ne 1
     or &listing_exists ne 1 then do;
    call symputx("qc_status", "FAIL");
    put "ERROR: independent synthetic denominator/cell check failed:"
        " subjects=&raw_subjects expected=&expected_subjects"
        " raw_demo_subjects=&raw_demo_subjects"
        " raw_visits=&raw_visits_count listing=&listing_count"
        " expected_visits=&expected_visits"
        " listing_mismatches=&listing_mismatch"
        " table_count=&table_count expected_table_count=&table_expected_count"
        " table_mismatches=&table_mismatch"
        " table_artifact=&table_exists listing_artifact=&listing_exists";
    stop;
  end;
  put "NOTE: independent synthetic denominator/cell check passed:"
      " subjects=&raw_subjects distinct subjects, visits=&raw_visits_count rows,"
      " listing cells match raw snapshot (missing values preserved),"
      " table denominators match raw demographics.";
  put "NOTE: automatic checks cover counts and structured cells only; human review"
      " of SAP interpretation, ODS layout, and final approval is still required.";
run;

data _null_;
  file "&VIYA_OUTPUT_PATH_QC_RESULT" dsd dlm=',' lrecl=32767;
  put "check,value,expected,status";
  put "raw_subjects,&raw_subjects,&expected_subjects,&qc_status";
  put "raw_demographics,&raw_demo_subjects,&expected_subjects,&qc_status";
  put "raw_visits,&raw_visits_count,&expected_visits,&qc_status";
  put "listing_rows,&listing_count,&expected_visits,&qc_status";
  put "listing_mismatches,&listing_mismatch,0,&qc_status";
  put "table_rows,&table_count,&table_expected_count,&qc_status";
  put "table_mismatches,&table_mismatch,0,&qc_status";
  put "table_artifact,&table_exists,1,&qc_status";
  put "listing_artifact,&listing_exists,1,&qc_status";
  put "overall,.,.,&qc_status";
run;

%put NOTE: reviewed artifact table=&VIYA_INPUT_TABLE;
%put NOTE: reviewed artifact listing=&VIYA_INPUT_LISTING;
