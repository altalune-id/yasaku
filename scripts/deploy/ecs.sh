#!/usr/bin/env bash
# Points one ECS service at an image and waits until it is stable: ECS_CLUSTER=<cluster> ecs.sh <service> <image:tag>
set -euo pipefail

service=${1:?usage: ecs.sh <service> <image:tag>}
image=${2:?usage: ecs.sh <service> <image:tag>}
cluster=${ECS_CLUSTER:?ECS_CLUSTER is not set}
container=${ECS_CONTAINER:-$service}

current=$(aws ecs describe-services --cluster "$cluster" --services "$service" \
  --query 'services[0].taskDefinition' --output text)
if [[ -z "$current" || "$current" == None ]]; then
  echo "ecs-deploy: service $service not found in cluster $cluster" >&2
  exit 1
fi

next=$(aws ecs describe-task-definition --task-definition "$current" --query taskDefinition --output json |
  jq --arg c "$container" --arg i "$image" '
    if any(.containerDefinitions[]; .name == $c) then . else error("container \($c) is not in the task definition") end
    | (.containerDefinitions[] | select(.name == $c) | .image) = $i
    | del(.taskDefinitionArn, .revision, .status, .requiresAttributes, .compatibilities, .registeredAt, .registeredBy)')

arn=$(aws ecs register-task-definition --cli-input-json "$next" \
  --query taskDefinition.taskDefinitionArn --output text)
aws ecs update-service --cluster "$cluster" --service "$service" --task-definition "$arn" >/dev/null
aws ecs wait services-stable --cluster "$cluster" --services "$service"

echo "ecs-deploy: $service -> $image ($arn)"
