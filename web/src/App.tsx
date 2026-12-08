import { Route, Routes } from 'react-router-dom'
import { Shell } from './components/Shell'
import { Landing } from './pages/Landing'
import { Placeholder } from './pages/Placeholder'

export default function App() {
  return (
    <Routes>
      <Route element={<Shell />}>
        <Route index element={<Landing />} />
        <Route path="grants/*" element={<Placeholder title="Grants" />} />
        <Route path="approvals/*" element={<Placeholder title="Approvals" />} />
        <Route path="activity" element={<Placeholder title="Activity" />} />
        <Route path="agents/*" element={<Placeholder title="Agents" />} />
        <Route path="demo" element={<Placeholder title="Demo" />} />
        <Route path="*" element={<Placeholder title="Not found" />} />
      </Route>
    </Routes>
  )
}
