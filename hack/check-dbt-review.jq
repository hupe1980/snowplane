# Run with jq -cse --slurpfile approved approval.json. Input documents are
# the project, repository, provider and independently resolved CI request.
# Output is a review key only. This filter has no deployment authority.
def nonempty: type == "string" and test("\\S") and (test("[[:cntrl:]]") | not);
def identifier: "\"" + gsub("\""; "\"\"") + "\"";
def current($kind; $uid; $generation):
  . as $obj
  | .apiVersion == "snowplane.hupe1980.github.io/v1alpha1" and .kind == $kind
    and ($uid | nonempty) and .metadata.uid == $uid
    and ($generation | type == "number" and . > 0 and floor == .)
    and .metadata.generation == $generation and .status.observedGeneration == $generation
    and .metadata.deletionTimestamp == null and .spec.paused != true
    and ([.status.conditions[]? | select(.type == "Ready") | .status == "True"
          and .observedGeneration == $obj.metadata.generation] == [true]);

def same_provider($p):
  .status.source as $s
  | .metadata.namespace == $p.metadata.namespace
    and .spec.providerRef.name == $p.metadata.name
    and (.spec.providerRef.namespace // .metadata.namespace) == $p.metadata.namespace
    and .spec.useRole == null and $s.resourceUID == .metadata.uid
    and $s.providerUID == $p.metadata.uid and $s.providerGeneration == $p.metadata.generation
    and $s.credentialVersion == $p.status.credentialVersion
    and $s.account == $p.status.identity.account and $s.region == $p.status.identity.region;

def safe_request:
  . as $r
  | ["account","region","database","schema","project","repositoryUID","commit",
     "projectDirectory","profile","runtime","target","role","warehouse"] as $names
  | (keys == ($names + ["autoCompile","defaultWriteback","externalAccessIntegrations"] | sort))
    and all($names[]; $r[.] | nonempty)
    and (.commit | test("^[0-9a-f]{40}\\z"))
    and (.projectDirectory | test("^(\\.|[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*)\\z"))
    and .autoCompile == false and .defaultWriteback == false and .externalAccessIntegrations == [];

def review:
  select(length == 4 and ($approved | length) == 1)
  | .[0] as $app | .[1] as $repo | .[2] as $p | .[3] as $plan
  | $approved[0] as $a | $plan.request as $r
  | select(($a.reviewID | test("^[A-Za-z0-9._-]{1,128}\\z")) and
           ($plan | keys) == ["executionFrozen","request"] and
           $plan.executionFrozen == true and $a.request == $r and ($r | safe_request))
  | select($p | current("ProviderConfig"; $a.providerUID; $a.providerGeneration))
  | select($p.spec.delegation == null and ($p.metadata.namespace | nonempty)
           and ($p.metadata.name | nonempty) and ($a.credentialVersion | nonempty)
           and $p.status.credentialVersion == $a.credentialVersion
           and $p.status.identity.account == $r.account and $p.status.identity.region == $r.region)
  | select($repo | current("GitRepository"; $r.repositoryUID; $a.repositoryGeneration) and same_provider($p))
  | select($app | current("DBTProject"; $a.uid; $a.generation) and same_provider($p))
  | select($app.spec.managementPolicies.observeOnly == true and $app.spec.deletionPolicy == "Orphan"
           and $app.spec.repositoryRef.namespace == null and $app.spec.repositoryRef.name == $repo.metadata.name)
  | $repo.status.showOutput as $git
  | select(($git.origin | nonempty) and $git.origin == $repo.spec.origin
           and ($git.name | nonempty) and $git.name == $repo.spec.name
           and $git.databaseName == $r.database and $git.schemaName == $r.schema)
  | select($app.spec.name == $r.project and $app.spec.runtime == $r.runtime and $app.spec.target == $r.target
           and $app.spec.projectDirectory == $r.projectDirectory and $app.spec.commit == $r.commit
           and $app.status.fullyQualifiedName == ([$r.database,$r.schema,$r.project] | map(identifier) | join(".")))
  | select(($app.status.observedCommit | test("^[0-9a-f]{40}\\z"))
           and (if $app.status.observedCommit == $r.commit then $app.status.deploymentState == "DeploymentObserved"
                else $app.status.deploymentState == "RevisionMismatch" end))
  | ["dbt-review", $a.reviewID, $a.uid, $a.generation, $a.providerUID, $a.credentialVersion];

# A malformed document must not print its contents in a filter diagnostic.
try review catch empty
