#!/bin/bash
#
# Service Account Setup Script for Banana Weather
#
# This script creates a dedicated Service Account for the application
# and assigns least-privilege permissions:
#   - Vertex AI User (project-level)
#   - Logging Writer (project-level)
#   - Firestore User (scoped via IAM condition to FIRESTORE_DATABASE)
#   - Storage Object Creator & Viewer (scoped to GENMEDIA_BUCKET)
#
# Prerequisites:
#   - The target GCS bucket (GENMEDIA_BUCKET) must exist before running this script.
#

set -eo pipefail

# Load env vars
if [ -f .env ]; then
  source .env
fi

PROJECT_ID="${GOOGLE_CLOUD_PROJECT:-${PROJECT_ID:-$(gcloud config get-value project 2>/dev/null)}}"
if [ -z "$PROJECT_ID" ]; then
  echo "❌ Error: GOOGLE_CLOUD_PROJECT or PROJECT_ID not set and no default gcloud project configured."
  exit 1
fi

SERVICE_NAME="${SERVICE_NAME:-banana-weather}"
GENMEDIA_BUCKET="${GENMEDIA_BUCKET:-${PROJECT_ID}-${SERVICE_NAME}}"
GENMEDIA_BUCKET="${GENMEDIA_BUCKET#gs://}"
FIRESTORE_DATABASE="${FIRESTORE_DATABASE:-banana-weather}"
SA_NAME="${SERVICE_NAME}-sa"
SA_EMAIL="${SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"

echo "------------------------------------------------"
echo "🚀 Setting up Service Account for $SERVICE_NAME"
echo "   Project: $PROJECT_ID"
echo "   Service Account: $SA_EMAIL"
echo "   GCS Bucket: gs://${GENMEDIA_BUCKET}"
echo "   Firestore DB: ${FIRESTORE_DATABASE}"
echo "------------------------------------------------"

# 1. Create Service Account
if gcloud iam service-accounts describe "$SA_EMAIL" --project "$PROJECT_ID" >/dev/null 2>&1; then
  echo "✅ Service Account already exists."
else
  echo "Creating Service Account..."
  gcloud iam service-accounts create "$SA_NAME" \
    --display-name="Service Account for $SERVICE_NAME" \
    --project "$PROJECT_ID"
  echo "✅ Service Account created."
fi

# 2. Grant Roles
echo "Granting permissions..."

# Vertex AI User (for Gemini & Veo)
gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/aiplatform.user" \
    --condition=None --quiet

# Logging Writer (for Cloud Run logs)
gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/logging.logWriter" \
    --condition=None --quiet

# Firestore User (scoped to the target database via IAM condition)
gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/datastore.user" \
    --condition="expression=resource.name == 'projects/${PROJECT_ID}/databases/${FIRESTORE_DATABASE}',title=firestore-${FIRESTORE_DATABASE}-only,description=Restrict Firestore access to the ${FIRESTORE_DATABASE} database" \
    --quiet

# Storage Object Creator & Viewer (scoped to the target bucket only)
if ! gcloud storage buckets describe "gs://${GENMEDIA_BUCKET}" --project "$PROJECT_ID" >/dev/null 2>&1; then
  echo "❌ Error: GCS bucket gs://${GENMEDIA_BUCKET} does not exist (or is not accessible)."
  echo "   Create the bucket first before running setup_sa.sh, e.g.:"
  echo "   gcloud storage buckets create gs://${GENMEDIA_BUCKET} --project=\"${PROJECT_ID}\" --location=us-central1"
  exit 1
fi

gcloud storage buckets add-iam-policy-binding "gs://${GENMEDIA_BUCKET}" \
    --project "$PROJECT_ID" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/storage.objectCreator" \
    --quiet

gcloud storage buckets add-iam-policy-binding "gs://${GENMEDIA_BUCKET}" \
    --project "$PROJECT_ID" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/storage.objectViewer" \
    --quiet

echo "------------------------------------------------"
echo "✅ Setup Complete!"
echo ""
echo "Note for existing deployments:"
echo "  If you previously ran an older setup_sa.sh, remove the legacy project-level bindings:"
echo "  gcloud projects remove-iam-policy-binding \"${PROJECT_ID}\" --member=\"serviceAccount:${SA_EMAIL}\" --role=\"roles/storage.objectAdmin\" --condition=None"
echo "  gcloud projects remove-iam-policy-binding \"${PROJECT_ID}\" --member=\"serviceAccount:${SA_EMAIL}\" --role=\"roles/datastore.user\" --condition=None"
echo ""
echo "Next Step:"
echo "1. Open 'deploy.sh'"
echo "2. Uncomment the line: ARGS+=( \"--service-account\" \"$SA_EMAIL\" )"
echo "3. Run ./deploy.sh"
echo "------------------------------------------------"
