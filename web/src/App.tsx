import { Route, Routes } from 'react-router'
import { ActivityProvider } from './activity'
import { Shell } from './components/Shell'
import { Activity } from './pages/Activity'
import { Agents } from './pages/Agents'
import { Approvals } from './pages/Approvals'
import { Demo } from './pages/Demo'
import { GrantDetail } from './pages/GrantDetail'
import { GrantNew } from './pages/GrantNew'
import { Grants } from './pages/Grants'
import { Landing } from './pages/Landing'
import { Placeholder } from './pages/Placeholder'
import { Receipt } from './pages/Receipt'
import { Sessions } from './pages/Sessions'
import { WalletProvider } from './wallet'

export default function App() {
  return (
    <WalletProvider>
      <ActivityProvider>
        <Routes>
          <Route element={<Shell />}>
            <Route index element={<Landing />} />
            <Route path="grants" element={<Grants />} />
            <Route path="grants/new" element={<GrantNew />} />
            <Route path="grants/:id" element={<GrantDetail />} />
            <Route path="sessions" element={<Sessions />} />
            <Route path="approvals" element={<Approvals />} />
            <Route path="approvals/:task" element={<Approvals />} />
            <Route path="activity" element={<Activity />} />
            <Route path="holds/:root/:pid" element={<Receipt />} />
            <Route path="agents" element={<Agents />} />
            <Route path="agents/:name" element={<Agents />} />
            <Route path="demo" element={<Demo />} />
            <Route path="*" element={<Placeholder title="Not found" />} />
          </Route>
        </Routes>
      </ActivityProvider>
    </WalletProvider>
  )
}
