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
# Every value comes from the release as it is, with only image.tag changed; the chart is
# this commit's, with its defaults for any value the release does not set. Only main's tip
# is deployed, so a late or re-run pipeline never downgrades the controller. A pod that is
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

# Helm: the runner's own if it has one, else a pinned release fetched into a temporary
# directory and checked against its published SHA-256 before it is run.
HELM_VERSION=v3.16.4
if ! command -v helm >/dev/null; then
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 sum=fc307327959aa38ed8f9f7e66d45492bb022a66c3e5da6063958254b9767d179 ;;
	aarch64 | arm64) arch=arm64 sum=d3f8f15b3d9ec8c8678fbf3280c3e5902efabe5912e2f9fcf29107efbc8ead69 ;;
	*) echo "deploy-hosted: no helm, and no pinned helm for $(uname -m)" >&2; exit 1 ;;
	esac
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	tgz="helm-$HELM_VERSION-linux-$arch.tar.gz"
	curl -fsSL -o "$tmp/$tgz" "https://get.helm.sh/$tgz"
	echo "$sum  $tmp/$tgz" | sha256sum -c --quiet - ||
		{ echo "deploy-hosted: $tgz does not match its pinned SHA-256" >&2; exit 1; }
	tar -xzf "$tmp/$tgz" -C "$tmp" "linux-$arch/helm"
	PATH="$tmp/linux-$arch:$PATH"
	echo "deploy-hosted: using helm $HELM_VERSION fetched for this job"
fi
command -v kubectl >/dev/null || { echo "deploy-hosted: kubectl is not installed on this runner" >&2; exit 1; }

# Deploy only the newest promoted commit. promote-to-main succeeds without moving main when
# main already holds a newer commit, and a pipeline can be re-run late: either way this
# commit is no longer main's tip, and deploying it would downgrade the controller.
if [ -n "${CI_COMMIT_SHA:-}" ] && [ -z "${HOSTED_DEPLOY_TAG:-}" ]; then
	git fetch -q origin main
	tip="$(git rev-parse FETCH_HEAD)"
	if [ "$tip" != "$CI_COMMIT_SHA" ]; then
		echo "deploy-hosted: main is at ${tip:0:8}, not this pipeline's ${CI_COMMIT_SHA:0:8}; nothing to deploy"
		exit 0
	fi
fi
helm ${KUBE[@]+"${KUBE[@]}"} -n "$NS" status "$RELEASE" >/dev/null ||
	{ echo "deploy-hosted: no release $RELEASE in namespace $NS" >&2; exit 1; }

# The chart's StatefulSet is named by the release's fullname; find it by the release label.
sts="$(kubectl ${KUBE[@]+"${KUBE[@]}"} -n "$NS" get statefulset -l "app.kubernetes.io/instance=$RELEASE" -o name | head -1)"
[ -n "$sts" ] || { echo "deploy-hosted: no StatefulSet for release $RELEASE" >&2; exit 1; }
was="$(kubectl ${KUBE[@]+"${KUBE[@]}"} -n "$NS" get "$sts" -o jsonpath='{.spec.template.spec.containers[0].image}')"
echo "deploy-hosted: $RELEASE in $NS, $was -> tag $TAG"

# --reset-then-reuse-values (Helm 3.14+) takes the new chart's defaults and then the
# release's own values, so a value a newer chart adds gets its default. Plain
# --reuse-values would leave it unset; it is used only on an older Helm, with a warning.
reuse=--reset-then-reuse-values
if ! helm upgrade --help 2>/dev/null | grep -q -- --reset-then-reuse-values; then
	echo "deploy-hosted: warning: this Helm lacks --reset-then-reuse-values; a value the chart added gets no default" >&2
	reuse=--reuse-values
fi
helm ${KUBE[@]+"${KUBE[@]}"} upgrade "$RELEASE" "$CHART" -n "$NS" "$reuse" --set-string image.tag="$TAG" >/dev/null
if ! kubectl ${KUBE[@]+"${KUBE[@]}"} -n "$NS" rollout status "$sts" --timeout="$TIMEOUT"; then
	echo "deploy-hosted: $sts did not roll out in $TIMEOUT. A pod that was not ready is not replaced:" >&2
	echo "  kubectl -n $NS get pods; delete the old pod to start the new image" >&2
	exit 1
fi
kubectl ${KUBE[@]+"${KUBE[@]}"} -n "$NS" get "$sts" -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}'
