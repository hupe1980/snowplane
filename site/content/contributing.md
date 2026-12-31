+++
title = "Contributing"
description = "Choose a contribution workflow, write a regression test and submit a Snowplane change for review."
weight = 280
[extra]
group = "Develop"
+++

A useful change starts with a small example of the expected behavior and a test that can detect a regression.

## Choose a workflow

- [Set up a development environment](@/development.md) to run tests or build the site.
- [Add a resource](@/adding-a-resource.md) to extend the Snowflake API.
- [Review reconciliation](@/architecture.md) to understand retries, status and finalizers.

## Submit a change

Keep Go types, generated CRDs, Helm manifests and examples consistent. Explain any changes to privileges, defaults, deletion or retry behavior. Include the commands used to verify the change. Remove credentials and customer data from examples and test output.
