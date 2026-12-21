import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import Admin from "./components/Admin";
import { tabOf } from "./route";
import "./styles.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <Admin tab={tabOf(location.search)} />
  </StrictMode>,
);
