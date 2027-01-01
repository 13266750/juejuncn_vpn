import { createRoot } from 'react-dom/client'
import * as service from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/service'
import { App } from './App'
import type { Business } from './business'
import type { Desktop } from './useDesktop'
import type { CoreAPI } from './useCores'
import './style.css'
import './workspace.css'

const api: Desktop & Business & CoreAPI = service
createRoot(document.getElementById('root')!).render(<App api={api} />)
