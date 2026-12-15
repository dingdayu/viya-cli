/* Synthetic summary listing for the repository workflow example.
 * The workflow's listing path receives the SAS output; no study data is real. */
ods listing;
title "Synthetic visit summary";
proc print data=work.synthetic_visit_profile noobs;
run;
title;
ods listing close;

%put NOTE: synthetic summary published;
