<div dir="rtl">

# Resberry VPN

[English](README.md) · **فارسی**

رزبری‌پای خودتان را به یک وای‌فای تبدیل کنید که همه‌چیز را از VPN رد می‌کند.
هر دستگاهی که به این وای‌فای وصل شود (گوشی، تلویزیون، کنسول، دستگاه مهمان) بدون
نصب هیچ برنامه‌ای پشت سرور VPN شما قرار می‌گیرد، و همه‌چیز از یک پنل تحت وب مدیریت
می‌شود.

![داشبورد](docs/screenshots/dashboard-light.png)

## امکانات

- **VPN برای دستگاه‌هایی که خودشان VPN ندارند:** تلویزیون هوشمند، کنسول، کتاب‌خوان.
- **سازگار با لینک‌هایی که دارید:** لینک اشتراک یا لینک تکی از نوع VLESS، VMess،
  Trojan، Shadowsocks، Hysteria2، TUIC و SOCKS5، روی TCP، WebSocket، gRPC،
  HTTPUpgrade یا XHTTP، با TLS یا REALITY.
- **تعویض سرور بدون قطع شدن وای‌فای**، یا حالت Auto که سریع‌ترین سرور را دنبال می‌کند.
- **Double VPN:** ترافیک از یک سرور وارد و از سرور دوم خارج می‌شود.
- **Kill switch از لحظه‌ی بوت:** اگر تونل قطع شود ترافیک دستگاه‌ها هم قطع می‌شود و
  از اینترنت عادی شما بیرون نمی‌رود.
- **بدون نشت DNS:** خود دستگاه به DNS جواب می‌دهد و از داخل تونل resolve می‌کند.
- **پنل ساده** با تم روشن و تیره که روی گوشی هم راحت کار می‌کند: ترافیک زنده،
  دستگاه‌های متصل، تست سرعت، تنظیمات وای‌فای، لاگ‌ها.
- **فقط مال خودتان:** یک فایل اجرایی روی دستگاه خودتان. بدون حساب کاربری و بدون cloud.

## نصب

پیش‌نیازها:

- رزبری‌پای ۳B+، ۴ یا ۵ (یا هر کامپیوتر ۶۴ بیتی با کارت وای‌فای که حالت Access Point
  را پشتیبانی کند) با **Raspberry Pi OS 64-bit، Ubuntu Server یا Debian**.
- **کابل شبکه** به مودم. رادیوی وای‌فای تبدیل به Access Point می‌شود، پس اینترنت
  ورودی باید با کابل باشد.

روی خود دستگاه این دستور را اجرا کنید:

</div>

```bash
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh | sudo bash
```

<div dir="rtl">

نصب‌کننده اسم وای‌فای و نام کاربری پنل را می‌پرسد (Enter یعنی پیش‌فرض)، رمزهای قوی
می‌سازد و در پایان آدرس پنل، نام کاربری، رمز پنل و رمز وای‌فای را نشان می‌دهد.
**رمزها را همان لحظه یادداشت کنید؛ دوباره نمایش داده نمی‌شوند.**

بعد پنل را باز کنید، در صفحه‌ی **Servers** لینک اشتراک یا لینک سرور را اضافه کنید،
**Connect** را بزنید و به وای‌فای وصل شوید.

برای نصب بدون پرسش و با تنظیمات دلخواه:

</div>

```bash
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh \
  | sudo bash -s -- --yes --ssid "MyWiFi" --country DE --band 5 --tls
```

<div dir="rtl">

فهرست کامل گزینه‌ها و کارهایی که نصب‌کننده روی سیستم انجام می‌دهد در
[README انگلیسی](README.md#install) آمده است.

## به‌روزرسانی، بازنشانی رمز، حذف

</div>

```bash
# به‌روزرسانی: همان دستور نصب را دوباره اجرا کنید. تنظیمات و سرورها حفظ می‌شوند.
curl -fsSL https://raw.githubusercontent.com/rohamrajabzadeh/raspberry-vpn/main/install.sh | sudo bash

# فراموشی رمز پنل:
sudo resberryd reset-password --password-stdin && sudo systemctl restart resberryd

# حذف کامل و برگرداندن تغییرات سیستم (با ‎--purge داده‌ها هم پاک می‌شوند):
sudo resberry-uninstall
```

<div dir="rtl">

## نکات امنیتی

- پنل به‌صورت پیش‌فرض HTTP است. اگر شبکه را با افراد غیرقابل‌اعتماد شریک هستید با
  گزینه‌ی `--tls` نصب کنید.
- هر کسی که رمز وای‌فای را داشته باشد به صفحه‌ی ورود پنل دسترسی دارد؛ رمز وای‌فای
  را طولانی انتخاب کنید.
- جزئیات کامل در [SECURITY.md](SECURITY.md).

## مستندات

[معماری](docs/architecture.md) · [عیب‌یابی](docs/troubleshooting.md) ·
[توسعه](docs/development.md)

## مجوز

این پروژه با مجوز [MIT](LICENSE) منتشر شده است. موتورهای
[sing-box](https://github.com/SagerNet/sing-box) و
[Xray-core](https://github.com/XTLS/Xray-core) توسط نصب‌کننده از پروژه‌های خودشان
دانلود می‌شوند و مجوز خودشان را دارند.

</div>
