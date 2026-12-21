#!/bin/bash
#
# Banana Weather Deployment Script
#
# This script deploys the "Banana Weather" application to Google Cloud Run.
# It handles loading configuration from a local .env file, resolving defaults
# for the Google Cloud project and resources, and executing the gcloud deploy command.
#
# Usage:
#   ./deploy.sh
#
# Configuration (.env):
#   Required:
#     GOOGLE_MAPS_API_KEY  - Google Maps API Key (Geocoding), or GOOGLE_MAPS_SECRET (Secret Manager ref, e.g. google-maps-key:latest)
#
#   Optional:
#     PROJECT_ID           - GCP Project ID (Defaults to active gcloud config)
#     REGION               - Cloud Run Region (Defaults to 'us-central1')
#     SERVICE_NAME         - Cloud Run Service Name (Defaults to 'banana-weather')
#     MAX_INSTANCES          - Cloud Run max instances cap (Defaults to '10')
#     CONCURRENCY            - Cloud Run max concurrent requests per instance (Defaults to '80')
#     MAX_CONCURRENT_WEATHER - Max concurrent uncached weather generation flights per instance (Defaults to backend default '20')
#     TRUSTED_PROXY_CIDRS  - Comma-separated CIDRs allowed to supply X-Forwarded-For
#                            (Defaults to Cloud Run internal proxy ranges: '169.254.0.0/16,10.0.0.0/8,127.0.0.0/8,::1/128')
#     TRUSTED_PROXY_HOPS   - Additional trusted proxy hops in X-Forwarded-For to skip from the right
#                            (Defaults to '0' for direct Cloud Run *.run.app; set to '1' behind Cloud Load Balancer / GCLB)
#

# Load environment variables from .env
if [ -f .env ]; then
  echo "Loading configuration from .env..."
  set -o allexport
  source .env
  set +o allexport
else
  echo "Error: .env file not found. Please create one with the required variables."
  exit 1
fi

# 1. Resolve Project ID
if [ -n "$GOOGLE_CLOUD_PROJECT" ]; then
  PROJECT_ID="$GOOGLE_CLOUD_PROJECT"
elif [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project 2>/dev/null)
  if [ -z "$PROJECT_ID" ]; then
    echo "Error: GOOGLE_CLOUD_PROJECT or PROJECT_ID not found in .env and no default project set in gcloud."
    exit 1
  fi
fi
echo "Using Google Cloud Project: $PROJECT_ID"

# 2. Set Defaults for Region and Service Name
REGION="${REGION:-us-central1}"                 # Cloud Run deploy region
SERVICE_NAME="${SERVICE_NAME:-banana-weather}"
# GenAI locations differ per service:
#   - Gemini 3 image models are served at "global" (also us/eu), NOT a region.
#   - Veo requires a regional endpoint (e.g. us-central1).
IMAGE_LOCATION="${IMAGE_LOCATION:-${GOOGLE_CLOUD_LOCATION:-global}}"
VEO_LOCATION="${VEO_LOCATION:-us-central1}"

# 3. Resolve Bucket Name (Default: project-service)
if [ -z "$GENMEDIA_BUCKET" ]; then
  GENMEDIA_BUCKET="${PROJECT_ID}-${SERVICE_NAME}"
  echo "Using default bucket name: $GENMEDIA_BUCKET"
fi

# 4. Resolve Firestore Database
if [ -z "$FIRESTORE_DATABASE" ]; then
  FIRESTORE_DATABASE="banana-weather"
  echo "Using default firestore database: $FIRESTORE_DATABASE"
fi

# 5. Check for Required API Keys / Secret References
if [ -z "$GOOGLE_MAPS_API_KEY" ] && [ -z "$GOOGLE_MAPS_SECRET" ]; then
  echo "Error: Missing GOOGLE_MAPS_API_KEY (or GOOGLE_MAPS_SECRET) in .env"
  exit 1
fi

# 6. Build Frontend
echo "🎨 Building Frontend (Flutter Web) for deployment..."
(cd frontend && flutter clean && flutter pub get && flutter build web)
if [ $? -ne 0 ]; then
  echo "Error: Flutter build failed."
  exit 1
fi

# 7. Deploy
# Resolve Service Account (Optional)
SA_NAME="${SERVICE_NAME}-sa"
SA_EMAIL="${SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"

echo "Deploying $SERVICE_NAME to $REGION in project $PROJECT_ID..."
echo "Image Location: $IMAGE_LOCATION | Veo Location: $VEO_LOCATION"
echo "Bucket: $GENMEDIA_BUCKET"
echo "Firestore DB: $FIRESTORE_DATABASE"

MAX_INSTANCES="${MAX_INSTANCES:-10}"
CONCURRENCY="${CONCURRENCY:-80}"
# Trusted proxy configuration for per-IP rate limiting (X-Forwarded-For):
#   - Direct Cloud Run (*.run.app): Google Front End (GFE) connects from Cloud Run's
#     internal proxy network and appends the connecting client IP as the rightmost
#     X-Forwarded-For entry. Keep TRUSTED_PROXY_HOPS=0.
#   - Cloud Load Balancer (GCLB) in front of Cloud Run: GCLB appends one extra proxy
#     hop to the right of the client IP. Set TRUSTED_PROXY_HOPS=1 (or add GCLB's
#     proxy CIDRs, e.g. 130.211.0.0/22,35.191.0.0/16, to TRUSTED_PROXY_CIDRS).
#     Do not set TRUSTED_PROXY_HOPS higher than the actual proxy count, or spoofed
#     leftmost X-Forwarded-For entries will be trusted.
TRUSTED_PROXY_CIDRS="${TRUSTED_PROXY_CIDRS:-169.254.0.0/16,10.0.0.0/8,127.0.0.0/8,::1/128}"
TRUSTED_PROXY_HOPS="${TRUSTED_PROXY_HOPS:-0}"

# Use '|' as gcloud's --set-env-vars delimiter (^|^) so commas inside TRUSTED_PROXY_CIDRS are preserved.
ENV_VARS="GOOGLE_CLOUD_PROJECT=$PROJECT_ID|IMAGE_LOCATION=$IMAGE_LOCATION|VEO_LOCATION=$VEO_LOCATION|GENMEDIA_BUCKET=$GENMEDIA_BUCKET|FIRESTORE_DATABASE=$FIRESTORE_DATABASE|GEMINI_IMAGE=${GEMINI_IMAGE:-gemini-nano-banana-2.1}|VEO_MODEL=${VEO_MODEL:-veo-3.1-lite-generate-001}|TRUSTED_PROXY_CIDRS=$TRUSTED_PROXY_CIDRS|TRUSTED_PROXY_HOPS=$TRUSTED_PROXY_HOPS"

if [ -n "$MAX_CONCURRENT_WEATHER" ]; then
  ENV_VARS="$ENV_VARS|MAX_CONCURRENT_WEATHER=$MAX_CONCURRENT_WEATHER"
fi

if [ -z "$GOOGLE_MAPS_SECRET" ]; then
  ENV_VARS="GOOGLE_MAPS_API_KEY=$GOOGLE_MAPS_API_KEY|$ENV_VARS"
fi

ARGS=(
  "$SERVICE_NAME"
  "--source" "."
  "--project" "$PROJECT_ID"
  "--region" "$REGION"
  "--max-instances" "$MAX_INSTANCES"
  "--concurrency" "$CONCURRENCY"
  "--allow-unauthenticated"
  "--set-env-vars" "^|^$ENV_VARS"
)

if [ -n "$GOOGLE_MAPS_SECRET" ]; then
  ARGS+=( "--set-secrets" "GOOGLE_MAPS_API_KEY=$GOOGLE_MAPS_SECRET" )
fi

# If you created a specific SA, uncomment the line below:
ARGS+=( "--service-account" "$SA_EMAIL" )

gcloud run deploy "${ARGS[@]}"
