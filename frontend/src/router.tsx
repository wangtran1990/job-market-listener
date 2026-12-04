import { BrowserRouter, Routes, Route } from "react-router";

function PagePlaceholder({ title }: { title: string }) {
  return (
    <main>
      <h1>{title}</h1>
      <p>Page under construction — @designer will build the full UI next.</p>
    </main>
  );
}

/**
 * Application router. Uses the unified `react-router` package (v8), NOT
 * `react-router-dom`. BrowserRouter is provided here; pages mount under it.
 */
export function Router() {
  return (
    <BrowserRouter>
      <Routes>
        <Route path="/" element={<PagePlaceholder title="Dashboard" />} />
        <Route path="/jobs" element={<PagePlaceholder title="Job Explorer" />} />
        <Route path="/cv-match" element={<PagePlaceholder title="CV Match" />} />
        <Route path="/ops" element={<PagePlaceholder title="Ops" />} />
      </Routes>
    </BrowserRouter>
  );
}
