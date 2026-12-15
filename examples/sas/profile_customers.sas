/* Synthetic subject profile summary for the repository workflow example. */
proc freq data=work.synthetic_subjects;
  tables treatment / missing out=work.synthetic_subject_profile;
run;

%put NOTE: synthetic subject profile complete;
