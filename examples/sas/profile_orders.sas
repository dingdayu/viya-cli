/* Synthetic visit profile for the repository workflow example. */
proc means data=work.synthetic_visits n nmiss mean std;
  class visit;
  var value;
  output out=work.synthetic_visit_profile;
run;

%put NOTE: synthetic visit profile complete;
