/* Deliberate negative example for debugging and recovery drills.
 * It emits a SAS ERROR in the log so the default QC gate fails even when the
 * Compute service reports the job as completed. Do not use as a deliverable. */
data _null_;
  put "ERROR: synthetic negative example - wrong denominator 3 (expected 4)";
  stop;
run;
