# jq -cse --slurpfile approved approval.json -f hack/check-streamlit-preview.jq
# Input is the Streamlit, ProviderConfig, then independent viewer evidence.
# Success only correlates a preview check. Nothing here authorizes a release.
def hold($reason): ("preview: " + $reason + "\n") | halt_error(1);
def require($ok; $reason): if $ok then . else hold($reason) end;
def safe_id: type == "string" and test("^[A-Za-z0-9._-]{1,128}\\z");
def integer: type == "number" and . > 0 and floor == .;
def restricted:
  test("^[A-Z_][A-Z0-9_$]{0,254}\\z") and
  (IN("ACCOUNTADMIN","SECURITYADMIN","ORGADMIN","GLOBALORGADMIN","SYSADMIN","USERADMIN","PUBLIC") | not);

def condition($type):
  .metadata.generation as $gen
  | [.status.conditions[]? | select(.type == $type)
     | .status == "True" and .observedGeneration == $gen] == [true];

def current($kind; $uid; $gen):
  .apiVersion == "snowplane.hupe1980.github.io/v1alpha1" and .kind == $kind
  and ($uid | safe_id) and .metadata.uid == $uid and .metadata.deletionTimestamp == null
  and ($gen | integer) and .metadata.generation == $gen and .status.observedGeneration == $gen
  and .spec.paused != true and condition("Ready");

def review:
  require(length == 3 and ($approved | length) == 1; "expected one approval, app, provider and viewer result")
  | .[0] as $app | .[1] as $p | .[2] as $v | $approved[0] as $a | $a.scope as $s
  | (now | floor) as $now
  | require(($a.reviewID | safe_id) and $v.reviewID == $a.reviewID
      and ([$a.approvedAt,$a.expiresAt,$v.checkedAt] | all(integer))
      and $a.approvedAt <= $v.checkedAt and $v.checkedAt <= $now
      and $now - $v.checkedAt < 900 and $now < $a.expiresAt;
      "check review ID, approval window and viewer result age")
  | require(($app | current("Streamlit"; $a.uid; $a.generation) and condition("Synced") and condition("LiveVersion"))
      and ($p | current("ProviderConfig"; $a.providerUID; $a.providerGeneration))
      and $v.uid == $a.uid and ($v.resourceVersion | safe_id) and $v.resourceVersion == $app.metadata.resourceVersion;
      "refresh the app, provider and live evidence")
  | $app.status as $st | $st.source as $src | $app.spec as $spec
  | require($app.metadata.namespace == $p.metadata.namespace and ($p.metadata.namespace | safe_id)
      and $spec.providerRef.name == $p.metadata.name and $spec.providerRef.namespace == null
      and $spec.managementPolicies.observeOnly == true and $spec.deletionPolicy == "Orphan"
      and $spec.useRole == null and $spec.from == null and $spec.externalAccessIntegrations == null
      and $p.spec.delegation == null and $st.binding == null
      and $st.comparison.observedGeneration == $a.generation and $st.comparison.outcome == "Match"
      and $src.resourceUID == $a.uid and $src.providerUID == $a.providerUID
      and $src.providerGeneration == $a.providerGeneration and ($a.credentialVersion | safe_id)
      and $src.credentialVersion == $a.credentialVersion and $p.status.credentialVersion == $a.credentialVersion;
      "use a local observe-only preview with current credentials and matching fields")
  | require($s == $v.scope and ([$s.account,$s.region,$s.database,$s.schema,$s.app,$s.warehouse,
       $s.mainFile,$s.viewerUser,$s.fixture] | all(safe_id))
      and ($s.artifactSHA256 | test("^[a-f0-9]{64}\\z"))
      and $p.status.identity.account == $s.account and $p.status.identity.region == $s.region
      and $src.account == $s.account and $src.region == $s.region
      and $p.spec.allowedDatabases == [$s.database] and $p.spec.allowedSchemas == [($s.database+"."+$s.schema)]
      and $spec.databaseName == $s.database and $spec.schemaName == $s.schema
      and $spec.name == $s.app and $spec.warehouseName == $s.warehouse;
      "verify the sandbox, artifact, fixture and viewer scope")
  | $st.showOutput as $show | $st.describeOutput as $d
  | require(([$s.owner,$s.inspector,$s.viewerRole] | all(restricted) and (unique | length) == 3)
      and $p.spec.role == $s.inspector and ($p.spec.user | ascii_upcase) != ($s.viewerUser | ascii_upcase)
      and $show.ownerRoleType == "ROLE" and $show.owner == $s.owner
      and $show.name == $s.app and $show.databaseName == $s.database and $show.schemaName == $s.schema
      and $show.queryWarehouse == $s.warehouse and $d.queryWarehouse == $s.warehouse
      and $d.name == $s.app and $d.mainFile == $s.mainFile and $d.runtime == "Warehouse"
      and $d.versionState == "LivePresent" and $d.externalAccessState == "NoneReported"
      and ($d.externalAccessIntegrations == null or $d.externalAccessIntegrations == []);
      "check separate roles, live warehouse app, filename and external access")
  | require($v.rendered == true and $v.liveFilesVerified == true and $v.restrictedRoleVerified == true
      and $v.fixtureVerified == true and $v.productionAccessDenied == true;
      "viewer, live artifact or data isolation check failed")
  | ["streamlit-preview",$a.reviewID,$a.uid,$v.resourceVersion];

try review catch hold("invalid input shape")
