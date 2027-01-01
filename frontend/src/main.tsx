import { createRoot } from 'react-dom/client'
import { loadManaged } from './managed'
import { App } from './App'
import './style.css'
import './workspace.css'

const root = createRoot(document.getElementById('root')!)
void loadManaged().then(api => root.render(<App api={api} />),
  () => root.render(<p role="alert">桌面服务加载失败，请重新打开应用。</p>))
