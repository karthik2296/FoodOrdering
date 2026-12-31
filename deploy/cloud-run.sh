#!/usr/bin/env bash
# Sets up the API on Google Cloud Run with a Cloud SQL PostgreSQL database.
# Safe to run again: it keeps what exists and deploys the current code.
#
#   ADMIN_EMAIL=you@example.com ./deploy/cloud-run.sh PROJECT_ID [REGION]
#
# Add SAMPLE_DATA=1 for two sample restaurants and starter FAQs.
set -euo pipefail
cd "$(dirname "$0")/.."

PROJECT=${1:?usage: ADMIN_EMAIL=you@example.com $0 PROJECT_ID [REGION]}
REGION=${2:-us-central1}
: "${ADMIN_EMAIL:?set ADMIN_EMAIL to the email address for the admin account}"
SERVICE=food-ordering-api
INSTANCE=food-ordering-db
RUN_SA=food-ordering-run@$PROJECT.iam.gserviceaccount.com
BUILD_SA=food-ordering-build@$PROJECT.iam.gserviceaccount.com

step() { printf '\n== %s\n' "$*"; }
g() { gcloud --project="$PROJECT" --quiet "$@"; }
exists() { g "$@" >/dev/null 2>&1; }

# New service accounts and permissions can take a minute or two to be usable.
retry() {
  local n
  for n in 1 2 3 4 5 6; do
    "$@" && return
    [ "$n" = 6 ] || { echo "Not ready yet, trying again in 20 seconds..."; sleep 20; }
  done
  return 1
}

# Reads the value from standard input, without a trailing newline.
save_secret() {
  exists secrets describe "$1" </dev/null || g secrets create "$1" --replication-policy=automatic </dev/null
  g secrets versions add "$1" --data-file=- >/dev/null
}
has_secret() { exists secrets versions describe latest --secret="$1"; }
allow_secret() {
  retry g secrets add-iam-policy-binding "$1" --member="serviceAccount:$2" \
    --role=roles/secretmanager.secretAccessor >/dev/null
}

g projects describe "$PROJECT" --format='value(projectId)' >/dev/null

step "Turning on the Google Cloud services this needs"
g services enable run.googleapis.com sqladmin.googleapis.com secretmanager.googleapis.com \
  cloudbuild.googleapis.com artifactregistry.googleapis.com iam.googleapis.com

step "Database (the first time takes about 10 minutes)"
exists sql instances describe "$INSTANCE" ||
  g sql instances create "$INSTANCE" --database-version=POSTGRES_16 --edition=enterprise \
    --tier=db-f1-micro --region="$REGION" --storage-size=10 --backup-start-time=08:00 --deletion-protection
CONNECTION=$(g sql instances describe "$INSTANCE" --format='value(connectionName)')
exists sql databases describe food --instance="$INSTANCE" || g sql databases create food --instance="$INSTANCE"

step "Passwords and keys"
if ! has_secret food-database-url; then
  PASSWORD=$(openssl rand -hex 24)
  if [ -n "$(g sql users list --instance="$INSTANCE" --filter='name=food' --format='value(name)')" ]; then
    g sql users set-password food --instance="$INSTANCE" --password="$PASSWORD"
  else
    g sql users create food --instance="$INSTANCE" --password="$PASSWORD"
  fi
  # The smallest database allows few connections: 3 instances x 5 fits.
  printf 'postgres://food:%s@/food?host=/cloudsql/%s&pool_max_conns=5' "$PASSWORD" "$CONNECTION" |
    save_secret food-database-url
fi
for secret in food-agent-api-key food-admin-password; do
  has_secret "$secret" || printf %s "$(openssl rand -hex 32)" | save_secret "$secret"
done

step "Permissions"
exists iam service-accounts describe "$RUN_SA" || g iam service-accounts create food-ordering-run
exists iam service-accounts describe "$BUILD_SA" || g iam service-accounts create food-ordering-build
retry g projects add-iam-policy-binding "$PROJECT" --member="serviceAccount:$RUN_SA" \
  --role=roles/cloudsql.client --condition=None >/dev/null
retry g projects add-iam-policy-binding "$PROJECT" --member="serviceAccount:$BUILD_SA" \
  --role=roles/run.builder --condition=None >/dev/null
for secret in food-database-url food-agent-api-key food-admin-password; do
  allow_secret "$secret" "$RUN_SA"
done

step "Building and deploying"
DB_SECRET=DATABASE_URL=food-database-url:latest
deploy() {
  # Anyone can reach the URL, so customers can browse. Placing orders needs the agent key or a login.
  g run deploy "$SERVICE" --source=. --region="$REGION" --allow-unauthenticated \
    --service-account="$RUN_SA" --build-service-account="projects/$PROJECT/serviceAccounts/$BUILD_SA" \
    --add-cloudsql-instances="$CONNECTION" --max-instances=3 --memory=256Mi \
    --set-env-vars="ADMIN_EMAIL=$ADMIN_EMAIL" \
    --set-secrets="$DB_SECRET,AGENT_API_KEY=food-agent-api-key:latest,ADMIN_PASSWORD=food-admin-password:latest"
}
deploy || {
  echo "That failed. New permissions can take a few minutes, so trying once more in 90 seconds..."
  sleep 90
  deploy
}
URL=$(g run services describe "$SERVICE" --region="$REGION" --format='value(status.url)')

if [ -n "${SAMPLE_DATA:-}" ]; then
  step "Sample data"
  IMAGE=$(g run services describe "$SERVICE" --region="$REGION" \
    --format='value(spec.template.spec.containers[0].image)')
  g run jobs deploy food-ordering-seed --image="$IMAGE" --region="$REGION" --args=seed \
    --service-account="$RUN_SA" --set-cloudsql-instances="$CONNECTION" --set-secrets="$DB_SECRET" \
    --max-retries=0 --execute-now --wait
fi

step "Checking"
curl -fsS --retry 5 --retry-all-errors "$URL/health"
curl -fsS "$URL/v1/agent/openapi.json" -o cx-agent-tool.json
# Lets CX Agent Studio read the agent key. Its account exists once you have opened it in this project.
CX_SA=service-$(g projects describe "$PROJECT" --format='value(projectNumber)')@gcp-sa-ces.iam.gserviceaccount.com
if g secrets add-iam-policy-binding food-agent-api-key --member="serviceAccount:$CX_SA" \
  --role=roles/secretmanager.secretAccessor >/dev/null 2>&1; then
  CX_NOTE="CX Agent Studio may read the agent key."
else
  CX_NOTE="CX Agent Studio is not set up in this project yet. Open it once, then run this script again."
fi

KEY_VERSION=$(g secrets versions list food-agent-api-key --filter=state=ENABLED --sort-by=~createTime \
  --limit=1 --format='value(name.basename())')

cat <<DONE


Done.

API address:         $URL
CX tool schema:      $PWD/cx-agent-tool.json
Agent key secret:    projects/$PROJECT/secrets/food-agent-api-key/versions/$KEY_VERSION
Admin email:         $ADMIN_EMAIL
Admin password:      gcloud secrets versions access latest --secret=food-admin-password --project=$PROJECT
$CX_NOTE
DONE
