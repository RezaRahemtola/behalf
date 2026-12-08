import { Route, Routes } from 'react-router'
import { Shell } from './components/Shell'
import { GrantDetail } from './pages/GrantDetail'
import { GrantNew } from './pages/GrantNew'
import { Grants } from './pages/Grants'
import { Landing } from './pages/Landing'
import { Placeholder } from './pages/Placeholder'
import { Sessions } from './pages/Sessions'
import { WalletProvider } from './wallet'

export default function App() {
  return (
    <WalletProvider>
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Landing />} />
          <Route path="grants" element={<Grants />} />
          <Route path="grants/new" element={<GrantNew />} />
          <Route path="grants/:id" element={<GrantDetail />} />
          <Route path="sessions" element={<Sessions />} />
          <Route path="approvals/*" element={<Placeholder title="Approvals" />} />
          <Route path="activity" element={<Placeholder title="Activity" />} />
          <Route path="agents/*" element={<Placeholder title="Agents" />} />
          <Route path="demo" element={<Placeholder title="Demo" />} />
          <Route path="*" element={<Placeholder title="Not found" />} />
        </Route>
      </Routes>
    </WalletProvider>
  )
}
