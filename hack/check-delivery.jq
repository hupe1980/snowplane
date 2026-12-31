# Input is a managed object followed by its ProviderConfig. The expected
# record is approved separately. Emit one stable review key or no output.
def current($object; $condition):
  [$object.status.conditions[]? | select(.type == $condition)] as $matches
  | ($matches | length) == 1
    and $matches[0].status == "True"
    and $matches[0].observedGeneration == $object.metadata.generation;

def generation: type == "number" and . > 0 and floor == .;
select(length == 2)
| select(($expected.generation | generation) and ($expected.providerGeneration | generation))
| .[0] as $o | .[1] as $p | $o.status.binding as $b | $o.status.source as $s
| select([$expected.uid, $expected.identifier, $expected.account, $expected.region,
          $expected.providerUID, $expected.credentialVersion, $expected.suite] | all(type == "string" and length > 0))
| select($o.apiVersion == "snowplane.hupe1980.github.io/v1alpha1" and
         ($o.kind == "Database" or $o.kind == "Schema" or $o.kind == "Warehouse"))
| select($p.kind == "ProviderConfig" and $p.apiVersion == $o.apiVersion)
| select($o.metadata.uid == $expected.uid and $o.metadata.generation == $expected.generation
         and $o.metadata.generation > 0 and $o.metadata.deletionTimestamp == null
         and $o.spec.paused != true and $o.spec.managementPolicies.observeOnly != true)
| select($p.metadata.uid == $expected.providerUID and $p.metadata.generation == $expected.providerGeneration
         and $p.metadata.generation > 0 and $p.metadata.deletionTimestamp == null
         and $o.spec.providerRef.name == $p.metadata.name
         and ($o.spec.providerRef.namespace // $o.metadata.namespace) == $p.metadata.namespace)
| select($p.status.observedGeneration == $expected.providerGeneration
         and $p.status.credentialVersion == $expected.credentialVersion
         and $s.credentialVersion == $expected.credentialVersion)
| select(current($p; "Ready") and current($o; "Ready") and current($o; "Synced"))
| select($o.status.observedGeneration == $expected.generation and
         $o.status.comparison.observedGeneration == $expected.generation and
         $o.status.comparison.outcome == "Match" and $o.status.comparison.truncated != true)
| select($s.providerUID == $expected.providerUID and $s.providerGeneration == $expected.providerGeneration
         and $s.resourceUID == $expected.uid)
| select([$p.status.identity, $s, $b] | all(.account == $expected.account and .region == $expected.region))
| select($b.phase == "Managed" and $b.ownerUID == $expected.uid and $b.providerUID == $expected.providerUID
         and $b.identifier == $expected.identifier and $b.pendingSince == null
         and ($b.origin == "Create" or $b.origin == "Adopt") and $b.origin == $expected.origin)
| [$expected.uid,$expected.generation,$expected.providerUID,$expected.providerGeneration,$expected.credentialVersion,$expected.suite]
