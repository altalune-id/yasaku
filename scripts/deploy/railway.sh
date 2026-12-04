#!/usr/bin/env bash
# Points one Railway service at an image and deploys it: RAILWAY_TOKEN=<project token> railway.sh <service> <image:tag>
set -euo pipefail

service=${1:?usage: railway.sh <service> <image:tag>}
image=${2:?usage: railway.sh <service> <image:tag>}
: "${RAILWAY_TOKEN:?RAILWAY_TOKEN (a project token) is not set}"

gql() {
  curl -fsS https://backboard.railway.com/graphql/v2 \
    -H "Project-Access-Token: $RAILWAY_TOKEN" \
    -H 'Content-Type: application/json' \
    -d "$1" |
    jq -e 'if .errors then (.errors[0].message | "railway api: \(.)\n" | halt_error(1)) else .data end'
}

scope=$(gql '{"query":"query { projectToken { projectId environmentId } }"}')
project_id=$(jq -r '.projectToken.projectId' <<<"$scope")
environment_id=$(jq -r '.projectToken.environmentId' <<<"$scope")

service_id=$(gql "$(jq -nc --arg id "$project_id" \
  '{query: "query($id: String!) { project(id: $id) { services { edges { node { id name } } } } }", variables: {id: $id}}')" |
  jq -r --arg name "$service" '.project.services.edges[].node | select(.name == $name) | .id')
if [[ -z "$service_id" ]]; then
  echo "railway-deploy: service $service not found in project $project_id" >&2
  exit 1
fi

gql "$(jq -nc --arg s "$service_id" --arg e "$environment_id" --arg image "$image" \
  '{query: "mutation($s: String!, $e: String!, $input: ServiceInstanceUpdateInput!) { serviceInstanceUpdate(serviceId: $s, environmentId: $e, input: $input) }",
    variables: {s: $s, e: $e, input: {source: {image: $image}}}}')" >/dev/null

deployment=$(gql "$(jq -nc --arg s "$service_id" --arg e "$environment_id" \
  '{query: "mutation($s: String!, $e: String!) { serviceInstanceDeployV2(serviceId: $s, environmentId: $e) }",
    variables: {s: $s, e: $e}}')" | jq -r '.serviceInstanceDeployV2')

echo "railway-deploy: $service -> $image (deployment $deployment)"
