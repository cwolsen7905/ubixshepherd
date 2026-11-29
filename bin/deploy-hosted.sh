#!/usr/bin/env bash
# deploy-hosted.sh: move a hosted Shepherd's Helm release to this pipeline's development
# image, then wait for its pod. Run by the deploy-hosted CI job after a green dev has been
# promoted to main; it can also be run by hand with the same settings.
#
# Settings (environment):
#   HOSTED_DEPLOY_NAMESPACE   the release's namespace (required; the job runs only when set)
#   HOSTED_DEPLOY_RELEASE     the Helm release name (default shepherd)
#   HOSTED_DEPLOY_KUBECONFIG  a kubeconfig path on the runner (default: kubectl's own)
#   HOSTED_DEPLOY_TAG         the image tag (default CI_COMMIT_SHORT_SHA)
#   HOSTED_DEPLOY_TIMEOUT     the rollout wait (default 300s)
#
# The chart and every other value come from the release as it is (helm --reuse-values),
# with only image.tag changed, so the chart in this commit is applied too. A pod that is
# not ready (before its owner account exists) is not replaced by a StatefulSet rollout;
# the script says so rather than waiting it out.
set -euo pipefail

NS="${HOSTED_DEPLOY_NAMESPACE:?set HOSTED_DEPLOY_NAMESPACE}"
RELEASE="${HOSTED_DEPLOY_RELEASE:-shepherd}"
TAG="${HOSTED_DEPLOY_TAG:-${CI_COMMIT_SHORT_SHA:?set HOSTED_DEPLOY_TAG}}"
TIMEOUT="${HOSTED_DEPLOY_TIMEOUT:-300s}"
KUBE=()
if [ -n "${HOSTED_DEPLOY_KUBECONFIG:-}" ]; then
	KUBE=(--kubeconfig "$HOSTED_DEPLOY_KUBECONFIG")
fi
CHART="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)/deploy/charts/shepherd"

command -v helm >/dev/null || { echo "deploy-hosted: helm is not installed on this runner" >&2; exit 1; }
helm "${KUBE[@]}" -n "$NS" status "$RELEASE" >/dev/null ||
	{ echo "deploy-hosted: no release $RELEASE in namespace $NS" >&2; exit 1; }

was="$(helm "${KUBE[@]}" -n "$NS" get values "$RELEASE" -o json | sed -n 's/.*"tag":"\([^"]*\)".*/\1/p' | head -1)"
echo "deploy-hosted: $RELEASE in $NS, image tag ${was:-unknown} -> $TAG"
helm "${KUBE[@]}" upgrade "$RELEASE" "$CHART" -n "$NS" --reuse-values --set image.tag="$TAG" >/dev/null

# The chart's StatefulSet is named by the release's fullname; find it by the release label.
sts="$(kubectl "${KUBE[@]}" -n "$NS" get statefulset -l "app.kubernetes.io/instance=$RELEASE" -o name | head -1)"
[ -n "$sts" ] || { echo "deploy-hosted: no StatefulSet for release $RELEASE" >&2; exit 1; }
if ! kubectl "${KUBE[@]}" -n "$NS" rollout status "$sts" --timeout="$TIMEOUT"; then
	echo "deploy-hosted: $sts did not roll out in $TIMEOUT. A pod that was not ready is not replaced:" >&2
	echo "  kubectl -n $NS get pods; delete the old pod to start the new image" >&2
	exit 1
fi
kubectl "${KUBE[@]}" -n "$NS" get "$sts" -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}'
