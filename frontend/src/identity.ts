import { createApp } from 'vue'
import Identity from './Identity.vue'

const legacy = new Map([
  ['projects-section', '/projects'], ['workspaces-section', '/workspaces'],
  ['environments-section', '/environments'], ['models-section', '/settings/models'],
  ['credentials-section', '/settings/credentials'], ['ssh-keys-section', '/settings/ssh-keys'],
  ['identity-section', '/settings/identity'], ['service-status', '/system/status'],
  ['commands-section', '/system/commands'], ['history-section', '/system/requests'],
  ['response-title', '/system/requests'],
])
const destination = legacy.get(location.hash.slice(1))
if (destination) {
  location.replace(destination)
} else {
  if (location.pathname === '/') history.replaceState(null, '', '/login')
  createApp(Identity, { registering: location.pathname === '/register' }).mount('#identity')
}
