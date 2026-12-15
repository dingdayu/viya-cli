/* Synthetic visit listing for the compute-plan diamond example.
 * Reads the actual prepared analysis from the upstream snapshot, sorted by
 * subject_id and visit, preserving missing values without imputation. */
options nosource nonotes;

proc import datafile="&VIYA_INPUT_ANALYSIS"
  out=work.analysis dbms=csv replace;
  getnames=yes;
run;

proc sort data=work.analysis out=work.listing_data;
  by subject_id visit;
run;

ods rtf file="&VIYA_OUTPUT_DIR/t-14-1-2.rtf" style=journal;
title "Listing 14.1.2: Visit summary (synthetic)";
proc report data=work.listing_data nowd;
  columns subject_id visit value;
  define subject_id / display "subject_id";
  define visit / display "visit";
  define value / display "value";
run;
title;
ods rtf close;

/* Same-source structured cell data for independent checking. Missing numeric
 * values remain missing (empty field in CSV). */
data _null_;
  file "&VIYA_OUTPUT_DIR/t-14-1-2.cells.csv" dsd dlm=',' lrecl=32767;
  if _n_ = 1 then put "subject_id,visit,value";
  set work.listing_data;
  put subject_id visit value;
run;

%put NOTE: synthetic listing written to &VIYA_OUTPUT_DIR;
