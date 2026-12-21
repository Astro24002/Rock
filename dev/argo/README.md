# Argo project CI templates

`project-ci.example.yaml` is a generic starting point. Replace its image, service
account, commands and Git authentication before using it.

`project-image.example.yaml` illustrates publishing the paired workflow outputs
`artifact_reference` and `artifact_digest`. Check out the exact Commit supplied
by Rock and publish the digest even when the build uses an existing image.
Without these outputs Rock can record CI success but has no artifact to verify.

Configure the Argo connection in platform settings. Store the reusable workflow
in the team and select it in project CI. Provision the referenced service
accounts, Secrets and ConfigMaps in the configured execution namespace. Keep
site-specific manifests outside the public source tree.
