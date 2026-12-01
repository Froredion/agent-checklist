import { NotFoundPage } from "nextra-theme-docs";

export const metadata = { title: "Page not found" };

export default function NotFound() {
  return (
    <NotFoundPage content="Tell us about this broken link" labels="broken-link">
      <h1>Page not found</h1>
    </NotFoundPage>
  );
}
