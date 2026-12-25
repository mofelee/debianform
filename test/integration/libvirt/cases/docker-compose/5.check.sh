assert_remote "the new compose content was written for the stopped project" \
  "grep -F 'loop8-stopped' /opt/debianform-compose-app/compose.yaml"
assert_remote "the stopped project was neither started nor recreated" \
  "id=\"\$(docker compose -p app -f /opt/debianform-compose-app/compose.yaml ps --all -q web)\" && test \"\$(docker inspect -f '{{.State.Running}} {{index .Config.Labels \"com.example.debianform\"}}' \"\$id\")\" = 'false loop8-content'"
