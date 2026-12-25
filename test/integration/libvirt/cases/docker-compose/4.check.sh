python3 "$CASE_DIR/assert-project-update.py" "$LOG_DIR/4.pre-apply-plan.json" 'env_file["app"]'
assert_remote "an env file change reached the running container" \
  "docker compose -p app -f /opt/debianform-compose-app/compose.yaml exec -T web sh -c 'test \"\$TOKEN\" = loop8-rotated-value'"
assert_remote_file_excludes "compose state does not contain the rotated env value" \
  "loop8-rotated-value" /var/lib/debianform-integration/docker-compose-state.json
assert_local_tree_excludes "plans and logs do not contain env values" "TOKEN=" "$LOG_DIR"
assert_local_tree_excludes "plans and logs do not contain the rotated env value" "loop8-rotated-value" "$LOG_DIR"
