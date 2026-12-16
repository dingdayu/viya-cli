/* Synthetic input preparation for the single-file workflow example.
 * No real study data, tenant URL, or credentials belong in this file.
 *
 * The plan binds &VIYA_INPUT_RAW_DEMOGRAPHICS and &VIYA_INPUT_RAW_VISITS to
 * the project-declared snapshots on shared storage. The programs read those
 * actual CSV/XLSX snapshots; datalines are not used as a substitute.
 * &VIYA_OUTPUT_DIR is this run's isolated output directory. */
options nosource nonotes;

proc import datafile="&VIYA_INPUT_RAW_VISITS"
  out=work.raw_visits dbms=csv replace;
  getnames=yes;
run;

proc import datafile="&VIYA_INPUT_RAW_DEMOGRAPHICS"
  out=work.raw_demographics dbms=xlsx replace;
  getnames=yes;
run;

proc sort data=work.raw_visits;
  by subject_id visit;
run;

proc sql;
  create table work.analysis as
  select d.subject_id length=8,
         d.treatment length=8,
         v.visit length=8,
         v.value
  from work.raw_demographics as d
  left join work.raw_visits as v
    on d.subject_id = v.subject_id
  order by d.subject_id, v.visit;
quit;

proc export data=work.analysis
  outfile="&VIYA_OUTPUT_DIR/analysis.csv"
  dbms=csv replace;
run;

%put NOTE: synthetic analysis data written from project raw snapshots to &VIYA_OUTPUT_DIR;
