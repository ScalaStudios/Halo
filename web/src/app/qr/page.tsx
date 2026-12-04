import type { Metadata } from "next";
import { AuthFrame } from "@/components/auth/auth-frame";
import { QrOpen } from "@/components/auth/qr-sign-in";
import { authMessages } from "@/lib/i18n/auth";
import { requestLocale } from "@/lib/i18n/server";

export async function generateMetadata(): Promise<Metadata> {
  const { pageTitle, pageDescription } = authMessages(await requestLocale()).qr;
  return { title: pageTitle, description: pageDescription };
}

export default async function QrPage() {
  const locale = await requestLocale();
  return (
    <AuthFrame locale={locale}>
      <QrOpen locale={locale} />
    </AuthFrame>
  );
}
