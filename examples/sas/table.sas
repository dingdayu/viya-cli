/* Synthetic subject disposition table for the single-file workflow example.
 * &VIYA_INPUT_ANALYSIS names the upstream intermediate data artifact.
 * &VIYA_OUTPUT_DIR is this task's isolated TFL directory. The structured CSV
 * is generated from the same sorted data as the ODS PDF so it can be checked
 * independently without parsing the presentation file. */
options nosource nonotes;

proc import datafile="&VIYA_INPUT_ANALYSIS"
  out=work.analysis dbms=csv replace;
  getnames=yes;
run;

proc sql;
  create table work.table_cells as
  select treatment, count(distinct subject_id) as n
  from work.analysis
  where not missing(subject_id)
  group by treatment
  order by treatment;
quit;

ods pdf file="&VIYA_OUTPUT_DIR/t-14-1-1.pdf" style=journal;
title "Table 14.1.1: Subject disposition (synthetic)";
proc report data=work.table_cells nowd;
  columns treatment n;
  define treatment / display "Treatment";
  define n / display "N";
run;
title;
ods pdf close;

proc export data=work.table_cells
  outfile="&VIYA_OUTPUT_DIR/t-14-1-1.cells.csv"
  dbms=csv replace;
run;

%put NOTE: synthetic table written to &VIYA_OUTPUT_DIR;
