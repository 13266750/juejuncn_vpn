import { createRoot } from 'react-dom/client'
import * as managed from '../bindings/github.com/13266750/juejuncn_vpn/internal/host/managedservice'
import { App } from './App'
import './style.css'
import './workspace.css'

createRoot(document.getElementById('root')!).render(<App api={managed} />)
