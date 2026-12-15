/* Synthetic input preparation for the repository workflow example.
 * No real study data, tenant URL, or credentials belong in this file. */
options nosource nonotes;

data work.synthetic_subjects;
  input subject_id $ treatment $ age;
  datalines;
S001 A 34
S002 A 41
S003 B 29
S004 B 52
;
run;

data work.synthetic_visits;
  input subject_id $ visit $ value;
  datalines;
S001 V1 12.4
S001 V2 13.1
S002 V1 9.8
S002 V2 .
S003 V1 15.2
S003 V2 14.7
S004 V1 11.1
S004 V2 11.9
;
run;

%put NOTE: synthetic inputs prepared;
