+++
title = "Snowplane | Kubernetes operator for Snowflake"
sort_by = "weight"

[[extra.faq]]
question = "What is Snowplane?"
answer = "Snowplane is an open source Kubernetes operator for Snowflake. It reconciles YAML manifests with Snowflake objects and reports their status through the Kubernetes API."
guide = "guides"
label = "How Snowplane works"

[[extra.faq]]
question = "Can I inspect a Snowflake database without changing it?"
answer = "Yes. Set `spec.managementPolicies.observeOnly: true` to read its status. To take ownership later, disable observation and set `adoptionPolicy: adopt`."
guide = "getting-started"
label = "Read an existing database"

[[extra.faq]]
question = "Does deleting a Kubernetes resource drop the Snowflake object?"
answer = "By default, no. `deletionPolicy: Orphan` keeps the object and its grants. Only supported kinds accept explicit cleanup with `Delete`. Database, Schema, SharedDatabase and SecondaryDatabase always retain their targets."
guide = "annotations"
label = "Check deletion policies"

[[extra.faq]]
question = "Can I manage Snowflake with Argo CD or Flux?"
answer = "Yes. Both can apply Snowplane manifests from Git. Install the CRDs first, wait for a ready provider and check deletion policies before enabling pruning."
guide = "gitops-argocd"
label = "Argo CD"
+++
