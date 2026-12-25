python3 "$CASE_DIR/assert-project-update.py" "$LOG_DIR/3.pre-apply-plan.json" file
assert_remote "a content-only compose change recreated the running container" \
  "id=\"\$(docker compose -p app -f /opt/debianform-compose-app/compose.yaml ps -q web)\" && test \"\$(docker inspect -f '{{.State.Running}} {{index .Config.Labels \"com.example.debianform\"}}' \"\$id\")\" = 'true loop8-content'"
