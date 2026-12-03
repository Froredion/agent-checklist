import { Footer, Layout, Navbar } from "nextra-theme-docs";
import { Head } from "nextra/components";
import { getPageMap } from "nextra/page-map";
import "nextra-theme-docs/style.css";

export const metadata = {
  metadataBase: new URL("https://docs.agent-checklist.com"),
  title: { default: "Agent Checklist docs", template: "%s | Agent Checklist docs" },
  description: "Set up Agent Checklist and get pinged when your coding agent finishes, fails or needs you.",
  icons: { icon: "/favicon.svg" },
};

const logo = (
  <span style={{ display: "flex", alignItems: "center", gap: 8, fontWeight: 700 }}>
    <img src="/favicon.svg" alt="" width={24} height={24} />
    Agent Checklist
  </span>
);

export default async function RootLayout({ children }) {
  return (
    <html lang="en" dir="ltr" suppressHydrationWarning>
      <Head color={{ hue: 147, saturation: 70, lightness: { light: 30, dark: 55 } }} />
      <body>
        <Layout
          navbar={<Navbar logo={logo} logoLink="/" projectLink="https://github.com/Froredion/agent-checklist" />}
          footer={<Footer>Agent Checklist</Footer>}
          pageMap={await getPageMap()}
          docsRepositoryBase="https://github.com/Froredion/agent-checklist/tree/main/apps/docs"
        >
          {children}
        </Layout>
      </body>
    </html>
  );
}
