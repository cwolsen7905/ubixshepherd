#!/usr/bin/env bash
# deploy-hosted.sh: move a hosted Shepherd to this pipeline's development image, then wait
# for its pod. Run by the deploy-hosted CI job after a green dev has been promoted to main;
# it can also be run by hand with the same settings.
#
# Settings (environment):
#   HOSTED_DEPLOY_NAMESPACE   the release's namespace (required; the job runs only when set)
#   HOSTED_DEPLOY_RELEASE     the Helm release name (default shepherd)
#   HOSTED_DEPLOY_KUBECONFIG  a kubeconfig path on the runner (default: kubectl's own)
#   HOSTED_DEPLOY_TAG         the image tag (default CI_COMMIT_SHORT_SHA)
#   HOSTED_DEPLOY_TIMEOUT     the rollout wait (default 300s)
#
# It changes only the image: of the release's StatefulSet (its containers and init
# containers) and of its backup CronJob, so a backup never runs a binary older than the
# store. It does not run Helm, so it needs no access to the namespace's Secrets; chart
# changes are deployed by hand. The tag it deployed is kept in the StatefulSet's
# shepherd.ubixsys.com/deployed-tag annotation: a later `helm upgrade` by hand must set
# image.tag to it, or it puts the older image back.
#
# Only main's tip is deployed, so a late or re-run pipeline never downgrades the
# controller. A pod that is not ready (before its owner account exists) is not replaced by
# a StatefulSet rollout; the script says so rather than waiting it out.
set -euo pipefail

NS="${HOSTED_DEPLOY_NAMESPACE:?set HOSTED_DEPLOY_NAMESPACE}"
RELEASE="${HOSTED_DEPLOY_RELEASE:-shepherd}"
TAG="${HOSTED_DEPLOY_TAG:-${CI_COMMIT_SHORT_SHA:?set HOSTED_DEPLOY_TAG}}"
TIMEOUT="${HOSTED_DEPLOY_TIMEOUT:-300s}"
KUBE=()
if [ -n "${HOSTED_DEPLOY_KUBECONFIG:-}" ]; then
	KUBE=(--kubeconfig "$HOSTED_DEPLOY_KUBECONFIG")
fi
k() { kubectl ${KUBE[@]+"${KUBE[@]}"} -n "$NS" "$@"; }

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

# The chart's objects are found by the release label.
sel="app.kubernetes.io/instance=$RELEASE"
sts="$(k get statefulset -l "$sel" -o name | head -1)"
[ -n "$sts" ] || { echo "deploy-hosted: no StatefulSet for release $RELEASE in $NS" >&2; exit 1; }
was="$(k get "$sts" -o jsonpath='{.spec.template.spec.containers[0].image}')"
image="${was%:*}:$TAG"
echo "deploy-hosted: $RELEASE in $NS, $was -> $image"

# ours prints name=<new image> for each container and init container of an object whose
# image is Shepherd's (any tag), and nothing for the others, such as the backup's kubectl
# snapshot container, which keep their own image.
ours() {
	local spec="$2"
	k get "$1" -o jsonpath="{range ${spec}.initContainers[*]}{.name}={.image}{\"\\n\"}{end}{range ${spec}.containers[*]}{.name}={.image}{\"\\n\"}{end}" |
		while IFS='=' read -r name img; do
			if [ "${img%:*}" = "${was%:*}" ]; then echo "$name=$image"; fi
		done
}

# The backup first, so it never runs older than the store the new pod may upgrade.
for cj in $(k get cronjob -l "$sel" -o name); do
	set -- $(ours "$cj" .spec.jobTemplate.spec.template.spec)
	[ $# -gt 0 ] || continue
	k set image "$cj" "$@" >/dev/null
	echo "deploy-hosted: $cj: $*"
done
set -- $(ours "$sts" .spec.template.spec)
[ $# -gt 0 ] || { echo "deploy-hosted: no container of $sts runs ${was%:*}" >&2; exit 1; }
k annotate "$sts" --overwrite "shepherd.ubixsys.com/deployed-tag=$TAG" >/dev/null
k set image "$sts" "$@" >/dev/null
echo "deploy-hosted: $sts: $*"

if ! k rollout status "$sts" --timeout="$TIMEOUT"; then
	echo "deploy-hosted: $sts did not roll out in $TIMEOUT. A pod that was not ready is not replaced:" >&2
	echo "  kubectl -n $NS get pods; delete the old pod to start the new image" >&2
	exit 1
fi
k get "$sts" -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}'
echo "deploy-hosted: a helm upgrade by hand must now set image.tag=\"$TAG\" (kept in the $sts annotation shepherd.ubixsys.com/deployed-tag)"
