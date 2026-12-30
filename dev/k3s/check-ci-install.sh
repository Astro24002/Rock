#!/usr/bin/env bash
# Read-only R8 installation checks. Do not print deployment values or credentials.
set -euo pipefail
ns=${1:-}
if [[ ! $ns =~ ^rock-(dev|rc)$ || ( $# != 1 && $# != 5 ) ]]; then
  echo "usage: bash $0 rock-dev|rock-rc [team_uuid project_uuid batch_uuid expected_count]" >&2
  exit 2
fi
[[ $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}') =~ ^https://(localhost|127\.0\.0\.1):6443$ ]]
k=(kubectl -n "$ns")
"${k[@]}" rollout status deployment/rock-server --timeout=30s
env_checks=$("${k[@]}" get deploy rock-server -o json | jq -er '
  (.spec.template.spec.containers[] | select(.name=="server") | .env | INDEX(.name)) as $e |
  {snapshots: ($e.ROCK_SOURCE_ROOT.value | length>0),
   ci_bucket: (($e.ROCK_CI_S3_BUCKET.value|length>0) and ($e.ROCK_CI_S3_ENDPOINT.value|length>0)
      and ($e.ROCK_CI_S3_ACCESS_KEY.valueFrom.secretKeyRef.name|length>0)
      and ($e.ROCK_CI_S3_SECRET_KEY.valueFrom.secretKeyRef.name|length>0)),
   pinned_images: ([$e.ROCK_CI_BUILDER.value,$e.ROCK_CI_PUBLISHER.value]|all(.[]; (. // "")|test("@sha256:[0-9a-f]{64}$"))),
   project: ($e.ROCK_CI_PROJECT.value|length>0),
   template_pins: ((($e.ROCK_CI_TEMPLATE_HASHES.value // "{}") | fromjson | length)==5)}')
echo "$env_checks"
missing=0
if ! jq -e 'all(.[]; .)' <<<"$env_checks" >/dev/null; then missing=1; fi
for name in container-build prepare check build publish; do
  if [[ -z $("${k[@]}" get workflowtemplate.argoproj.io "rock-$name-v1" --ignore-not-found -o name) ]]; then
    echo "Missing WorkflowTemplate: rock-$name-v1" >&2
    missing=1
  fi
done
if [[ -z $("${k[@]}" get sa rock-workflow-executor --ignore-not-found -o name) ]]; then
  echo "Missing executor identity" >&2
  missing=1
fi
if ((missing)); then
  echo "CI prerequisites incomplete; refusing to report a successful batch." >&2
  exit 1
fi
if (( $# == 1 )); then
  echo 'CI configuration present; no batch or remote registry verified.'
  exit 0
fi
for id in "$2" "$3" "$4"; do
  [[ $id =~ ^[a-f0-9]{8}-([a-f0-9]{4}-){3}[a-f0-9]{12}$ ]] || exit 2
done
[[ $5 =~ ^[1-9][0-9]*$ ]] || exit 2
result=$("${k[@]}" exec -i rock-postgresql-0 -- psql -XAtq -U rock -d rock -v ON_ERROR_STOP=1 \
  -v team="$2" -v project="$3" -v batch="$4" -v expected="$5" <<'SQL'
BEGIN READ ONLY;
SET LOCAL statement_timeout='10s';
WITH runs AS (
  SELECT id, team_id, project_id, branch, commit_sha, status,
         convert_from(configuration,'UTF8')::jsonb->'dockerfile' AS build,
         convert_from(result,'UTF8')::jsonb AS result
  FROM project_ci_runs WHERE team_id=:'team' AND project_id=:'project'
), batch AS (
  SELECT * FROM runs WHERE build->>'batch_id'=:'batch'
), verified AS (
  SELECT DISTINCT r.id, p.id AS plan, s.id AS snapshot
  FROM batch r
  JOIN git_snapshots s ON s.team_id=r.team_id AND s.project_id=r.project_id
    AND s.id=r.build->>'snapshot_id' AND s.tree_digest=r.build->>'tree_digest'
    AND s.commit_sha=r.commit_sha AND s.branch=r.branch
  JOIN project_build_plans p ON p.team_id=r.team_id AND p.project_id=r.project_id
    AND p.id=r.build->>'plan_id' AND p.version::text=r.build->>'plan_version'
    AND p.pipeline_template=r.build->>'pipeline_template' AND p.pipeline_digest=r.build->>'pipeline_digest'
  JOIN artifact_origins o ON o.team_id=r.team_id AND o.project_id=r.project_id
    AND o.run_id=r.id AND o.commit_sha=r.commit_sha AND o.branch=r.branch
    AND o.availability='available' AND o.checked_at IS NOT NULL
    AND o.image_reference=r.build->>'target' AND o.image_reference=r.result->>'artifact_reference'
  JOIN artifacts a ON a.team_id=r.team_id AND a.id=o.artifact_id AND a.digest=r.result->>'artifact_digest'
  JOIN platform_registries reg ON reg.endpoint='https://'||a.registry_host AND reg.category='image'
  JOIN platform_registry_images i ON i.registry_key=reg.registry_key AND i.repository=a.repository
  WHERE r.status='succeeded' AND r.result->>'workflow_uid'<>''
    AND r.build->>'pipeline_template'='container-build@1'
    AND starts_with(o.image_reference,a.registry_host||'/'||a.repository||':')
    AND (convert_from(i.tags,'UTF8')::jsonb->'tags') ? split_part(o.image_reference,':',-1)
)
SELECT json_build_object('runs',(SELECT count(*) FROM batch),'verified',count(*),
  'plans',count(DISTINCT plan),'snapshots',count(DISTINCT snapshot),
  'ok',(SELECT count(*) FROM batch)=:expected AND count(*)=:expected
    AND count(DISTINCT plan)=:expected AND count(DISTINCT snapshot)=1)
FROM verified;
ROLLBACK;
SQL
)
jq . <<<"$result"
jq -e '.ok' <<<"$result" >/dev/null
