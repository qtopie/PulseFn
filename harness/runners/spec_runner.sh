#!/usr/bin/env bash
set -euo pipefail

echo "[Harness Runner] Executing Spec BDD Scenarios and Invariant Assertions..."

# 1. Check Serverless Serving Spec BDD
if [ -f "testings/serverless/serving_test.sh" ]; then
    echo "--> Running testings/serverless/serving_test.sh..."
    bash testings/serverless/serving_test.sh
fi

echo "[Harness Runner] All Spec BDD assertions completed successfully."
