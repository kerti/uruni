# Uruni — Dokumen Kebutuhan Produk (PRD)

**Versi 0.1 · 2026-08-08 · Status: draf (pra-kode)**

Dokumen pendamping: [`Positioning.md`](./Positioning.md) · [`Decisions.md`](./Decisions.md). Berlandaskan wawancara bendahara #1 (disimpan di vault kerja privat, bukan di repo publik ini). PRD ini menerjemahkan dokumen-dokumen tersebut menjadi kebutuhan konkret untuk versi pertama.

*Catatan: ini terjemahan dari `PRD.md` (bahasa Inggris), yang tetap menjadi versi acuan.*

---

## 1. Ringkasan

Uruni adalah aplikasi mobile, ditopang oleh **server milik komunitas sendiri yang selalu aktif (self-hosted)**, yang memungkinkan seorang bendahara — yang terpaksa dan bukan akuntan — mencatat setiap transaksi langsung dari ponselnya dan selalu tahu bahwa saldo yang tercatat cocok dengan uang yang sebenarnya. Versi pertama melayani satu persona yang sudah tervalidasi dan mengerjakan satu tugas dengan sangat baik: **menjaga dana bersama sebuah kelompok kecil tetap rapi dan jujur, dengan sesedikit mungkin harus berpikir.**

## 2. Masalah (tervalidasi)

Dari wawancara #1 (bendahara unit kantor, 8 orang, ~Rp1–2 juta/bulan):

- Tugas yang paling sulit dan paling tidak disukainya adalah **rekonsiliasi** — mencocokkan saldo yang tercatat dengan uang yang sebenarnya. Uang berada di dua tempat (dompet tunai + rekening bank *pribadi* yang tercampur dengan gaji), kas rutin dan kas insidentil sering tergabung, dan ada saja yang mengambil uang tunai untuk belanja lalu lupa mencatatnya. Akibatnya angkanya melenceng dan ia harus mencari-cari selisihnya.
- **Menagih yang telat bukanlah beban** (kelompok kecil, semua bayar habis gajian, ditagih langsung sudah cukup).
- **Transparansi bukan kebutuhan yang dirasakan** — anggota tidak pernah membaca catatannya — meskipun ia ingin fitur itu *tetap ada* karena tanggung jawab moral.
- Saat ini ia memakai laptop (Google Sheets), tetapi **ingin mengerjakan semuanya dari ponsel**.
- Syarat agar mau pindah: harus **lebih sederhana daripada spreadsheet dan cukup andal untuk menggantikannya** — "kalau malah bikin tambah rumit" adalah pembatal; "tidak usah berpikir" adalah impiannya.

## 3. Pengguna sasaran

**Utama:** bendahara dadakan sebuah kelompok kecil (kira-kira 5–20 orang) yang mengelola iuran rutin ditambah pengumpulan sesekali, ingin bekerja dari ponsel, dan memiliki akses ke seseorang yang cukup teknis untuk menjalankan server (untuk pengguna wawancara #1, orang itu adalah pemelihara aplikasi/maintainer).

**Secara eksplisit bukan (v1):** kelompok besar (RT dengan puluhan kepala keluarga), bendahara tanpa pendamping teknis, dan siapa pun yang butuh pembukuan setara akuntansi. Sesuai prinsip proyek, kita tidak menggeneralisasi secara berlebihan.

## 4. Tujuan & bukan-tujuan

**Tujuan**

1. Mencatat transaksi apa pun dari ponsel dalam beberapa ketukan, di mana saja.
2. Selalu menampilkan saldo berjalan yang jujur, dan membuat rekonsiliasi (catatan vs. uang tunai + bank yang sebenarnya) menjadi mudah.
3. Memodelkan bentuk uang kelompok yang sebenarnya: dua lokasi, pos, iuran per kategori, dan talangan (reimbursement).
4. Cukup andal untuk menjadi satu-satunya catatan — aman meski ponsel hilang.
5. Lebih sederhana daripada spreadsheet yang digantikannya.

**Bukan-tujuan (v1)**

- Pengingat pembayaran / penagihan otomatis.
- Login anggota atau portal anggota (sebagai gantinya ada tautan laporan publik hanya-baca — tanpa akun).
- Integrasi QRIS/payment gateway, sinkronisasi bank, atau alur yang mewajibkan nota.
- Jurnal akuntansi, dasbor analitik, atau multi-mata-uang.
- Segala hal dalam daftar "sistem operasi RT" (data warga, pemungutan suara, pengaduan, inventaris).

## 5. Prinsip (mengikat)

- Kelompok kecil lebih dulu
- Lebih sederhana daripada spreadsheet, cukup andal untuk menggantikannya
- Mengutamakan ponsel (mobile-first)
- Angkanya selalu cocok, dan Uruni membuktikannya
- Catatan yang tidak bisa hilang
- Datamu tetap milikmu (self-hosted; proyek tidak menyimpan apa pun)
- Gratis selamanya
- Tanpa penambahan fitur berlebihan (no feature creep)

## 6. Konsep inti & model informasi

Satu server komunitas menampung satu atau lebih **Dana (Fund)** (untuk pengguna yang tervalidasi, satu dana bersama sudah cukup; modelnya memungkinkan lebih tanpa menambah kerumitan antarmuka).

Entitas utama:

- **Dana (Fund)** — kas bersama. Memiliki nama, mata uang (IDR), dan zona waktu (WIB, WITA, atau WIT).
- **Akun/Lokasi** — tempat uang secara fisik berada: satu daftar yang dinamai sendiri oleh bendahara, masing-masing berjenis tunai atau bank. Satu dana boleh punya beberapa lokasi dari jenis mana pun, boleh juga hanya satu; nama yang tampil adalah nama yang ia ketik sendiri, dan bawaan awalnya "Tunai". Lokasi bisa ditambah dan diganti namanya kemudian, dan lokasi yang sudah terpakai dinonaktifkan, bukan dihapus - setelah uangnya dipindahkan ke tempat lain, karena lokasi yang nonaktif tidak pernah dihitung lagi. Saldo tercatat dilacak *per lokasi* karena pemisahan inilah sumber selisihnya. (v1 mengasumsikan rekening bank bisa jadi rekening pribadi; Uruni hanya melacak bagian yang merupakan kas sesuai yang dilaporkan bendahara.)
- **Pos** — setiap transaksi diberi pos: `Kas Utama` (rutin), sebuah **amplop** bernama (mis. "Duka Pak Budi"), atau `Titipan/Pass-through` (mis. uang seragam tim yang nanti dibayarkan ke konveksi). Satu saldo riil yang tergabung, dipisahkan *secara makna*, bukan uang yang dipisah-pisah secara fisik.
- **Anggota** — nama + kategori iuran, dengan kategori yang dicatat bulan demi bulan: perubahan berlaku mulai suatu bulan dan tidak pernah menghitung ulang bulan-bulan sebelumnya. Tidak butuh email/nomor telepon (meminimalkan data yang disimpan).
- **Nominal iuran** — besar iuran per kategori (mis. warga tetap 50rb, kontrak 30rb, kategori baru yang nominalnya belum ditentukan), berlaku mulai suatu bulan sampai nominal berikutnya. Nominal yang salah diperbaiki dengan menyatakan bulannya lagi: semua bulan yang dicakupnya dihitung ulang, baris sebelumnya tetap tersimpan, dan yang sudah dibayar tidak bergerak.
- **Transaksi** — pemasukan atau pengeluaran; nominal; tanggal; lokasi; pos; kaitan anggota opsional (untuk iuran/talangan); kaitan opsional ke transaksi yang dibatalkannya; catatan opsional; foto nota opsional. Bersifat permanen setelah diposting (koreksi dibuat sebagai entri penyesuaian baru) agar catatan tetap tepercaya. Nominal paling besar Rp999.999.999.999 dan tanggal jatuh dari tahun 2000 sampai hari ini menurut zona waktu dana, sehingga jempol yang terpeleset ditolak, bukan diposting. Menyimpan entri yang sama lagi tepat setelah jawabannya hilang tidak mencatatnya dua kali: tiap pengiriman membawa kunci, dan server mengingatnya selama sehari (di luar cadangan).
- **Amplop** — pengumpulan ringan untuk satu peristiwa: keperluan/peristiwa, sumbangan masuk, penyaluran keluar, dan **sisa** yang dialihkan ke Kas Utama saat amplop ditutup.
- **Snapshot rekonsiliasi** — rekaman pada satu titik waktu tentang saldo yang diharapkan vs. yang sebenarnya per lokasi, selisih yang ada, dan cara penyelesaiannya.

## 7. Kebutuhan fungsional

### 7.1 Penyiapan & akses
- Bendahara masuk ke server *komunitasnya sendiri* (satu peran bendahara di v1; peran "hanya-lihat" opsional menyusul). Tidak ada akun Uruni terpusat.
- Penyiapan awal: memberi nama dana dan memilih zona waktunya (WIB, WITA, atau WIT, terpilih otomatis dari ponsel), menambahkan anggota beserta kategorinya, mengatur nominal iuran, mengatur saldo awal untuk tiap lokasi.
- **Riwayat Uruni dimulai saat mulai dipakai.** Saldo awal sudah memuat segala hal sebelumnya, sehingga tanggal bergabung dan nominal iuran mengikuti saat penyiapan dan tidak ada periode lampau yang dihitung sebagai tagihan. Pembayaran yang sudah lunas tidak dicatat ulang: uangnya sudah *ada di dalam* saldo awal, dan mencatatnya kedua kali akan membuat saldo tercatat menggelembung selamanya. Pengecualiannya adalah **tunggakan yang masih nyata** — iuran yang memang belum dibayar anggota tidak pernah masuk ke saldo awal, jadi memundurkan tanggal bergabung anggota itu (beserta bulan berlaku nominalnya) membuat periode-periode tersebut tampil sebagai belum terbayar, dan pembayarannya bertanggal hari uang itu benar-benar masuk.

### 7.2 Mencatat transaksi (tindakan sehari-hari)
- Tombol "tambah" yang menonjol dan bisa dijangkau dengan satu ketukan dari layar utama.
- Kolom minimal: nominal, masuk/keluar (bawaan keluar), lokasi dan pos, tanggal (bawaan hari ini). Catatan dan foto opsional. **Tidak ada yang dipilihkan kecuali satu-satunya pilihan:** lokasi dan pos kosong sampai dipilih, kecuali kas hanya punya satu, atau formulir dibuka dari tempat yang sudah menentukannya (pos amplop itu sendiri, iuran seorang anggota). Lokasi yang diingat pernah membuat setoran ke bank tercatat sebagai tunai, dan salah lokasi justru kesalahan yang dicari cek kas.
- Uang yang hanya berpindah tempat (tunai ke bank, "Pindah lokasi") atau berpindah pos ("Pindah pos") dicatat sebagai pemindahan yang tidak mengubah nilai, dan pos sebuah baris yang sudah tercatat bisa diperbaiki belakangan ("Perbaiki pos") - keduanya tidak menggerakkan saldo kas.
- Transaksi yang salah dicatat dibatalkan dengan entri baru, bukan dihapus: pembatalan itu bertanggal sama dengan transaksi aslinya, kecuali kas sudah dicek sejak itu, dan kalau begitu bertanggal hari ini.
- Pencatatan harus terasa responsif; server adalah satu-satunya sumber kebenaran dan mengonfirmasi penulisan dengan cepat.
- Konektivitas: **aplikasi membutuhkan koneksi aktif.** Saat offline, aplikasi sengaja tidak tersedia — dengan status "butuh koneksi" yang jelas, tanpa data lokal dan tanpa antrean. Ini pilihan pengguna: ia lebih memilih tidak ada kerancuan "salinan mana yang benar?" ketimbang kemampuan offline apa pun.

### 7.3 Iuran
- Melihat anggota dan, untuk periode berjalan, siapa yang sudah bayar / bayar sebagian / bayar di muka (ada yang membayar beberapa bulan sekaligus).
- Menandai pembayaran iuran (nominal terisi otomatis dari kategori anggota, dapat diubah; lokasi; tunai/transfer).
- Membatalkan pembayaran iuran yang salah dicatat (salah anggota, tercatat dua kali) — pembayaran itu dibalik dengan entri baru, bukan dihapus, dan anggota kembali terbaca belum bayar untuk periode tersebut.
- Status tiap anggota selama dua belas bulan terakhir dalam sekali lihat - hanya status, tanpa hitungan atau nominal ([ADR-044](./ADR/044-twelve-months-of-dues.md)).
- **Memutihkan** iuran anggota untuk satu bulan atau lebih saat kelompok memutuskan ia tidak perlu membayar (rumah terbakar, kemalingan, keluarga berduka) - kata di antarmuka adalah **"Putihkan"**, sama seperti untuk talangan. Tidak ada uang yang bergerak; bulan itu terbaca *Diputihkan*, tidak pernah lunas, keluar dari tunggakan, dan dapat dibatalkan. Catatannya hanya untuk bendahara, tidak pernah tampil di laporan publik ([ADR-050](./ADR/050-waiving-a-members-dues.md)).
- Tampilan sederhana "belum bayar". **Tanpa pengingat, tanpa penagihan otomatis.**

### 7.4 Talangan (reimbursement)
- Mencatat bahwa seorang anggota menalangi lebih dulu → menjadi utang kepadanya.
- Menyelesaikan talangan saat dibayar kembali. Nota opsional dan tidak pernah wajib (parkir Rp2.000 tak perlu nota). Baris buku besar pembayarannya terdeskripsi otomatis — anggota yang diganti dan catatan klaimnya sendiri — sehingga aktivitas terbaru dan laporan terbaca sebagai talangan, bukan nominal telanjang. (Ditambahkan 2026-09-08.)
- **Putihkan** saat anggota memaafkan utangnya — label di antarmuka adalah "Putihkan". Klaim tetap tercatat dalam riwayat; ia hanya berhenti menjadi utang. Dapat dibatalkan, karena pemutihan juga bisa salah dicatat.
- **Ubah atau hapus klaim yang salah dicatat** — nominal salah, anggota salah, atau seharusnya tidak ada. Hanya sebelum diselesaikan: setelah itu pembayaran sudah menjadi baris buku besar yang diposting, dan koreksinya adalah entri penyesuaian biasa.
- **Dibelanjakan saat ditalangi, dibayar saat diselesaikan.** Talangan yang sudah dibayar dihitung sebagai pengeluaran pada hari anggota menalanginya, di posnya - uang keluar bulan itu, baris transaksi di laporan, Arus kas - sementara uangnya keluar dari kas pada hari talangan dibayar, dan itulah yang ditunjukkan setiap saldo dan cek kas. Bulan yang hanya memuat salah satu sisinya menampilkan selisihnya di alurnya sebagai *Talangan dibayar kemudian* (+) atau *Pelunasan talangan sebelumnya* (-). Talangan tidak bisa dibayar sebelum tanggal ditalangi. Amplop tidak bisa ditutup selama masih ada talangan yang belum dibayar atau diputihkan. (Ditambahkan 2026-11-19, [ADR-051](./ADR/051-a-talangan-is-spent-when-it-was-fronted.md).)

### 7.5 Amplop
- Membuka amplop untuk sebuah peristiwa (sakit, duka, kelahiran, pernikahan).
- Mengumpulkan sumbangan sekali jalan dan mencatat penyalurannya.
- Sumbangan boleh mencantumkan anggota yang memberi (opsional — tamu atau penyumbang tanpa nama tetap tanpa nama). Amplop boleh menetapkan **sumbangan minimal per anggota** dan menyebut anggota yang **dituju**, yang tidak diharapkan menyumbang.
- Menampilkan siapa yang sudah menyumbang dan berapa, dibandingkan anggota yang aktif pada hari amplop dibuka, di layar amplop dan di laporan publik. Tampilan sederhana "belum menyumbang". **Tanpa pengingat, tanpa penagihan otomatis.** ([ADR-034](./ADR/034-envelope-participation.md))
- Sumbangan yang tercatat atas nama anggota yang salah dibalik dengan entri baru lalu dicatat ulang, seperti pembayaran iuran (§7.3).
- Saat ditutup, tampilkan sisanya dan **alihkan ke Kas Utama** lewat satu formulir singkat: lokasi tempat sisa itu berada, tanggal, dan catatan opsional.
- Nama acaranya bisa diperbaiki kapan saja, saat amplop terbuka maupun sudah ditutup - mengganti nama tidak menggerakkan uang dan tidak membuat entri.

### 7.6 Titipan
- Mencatat uang yang dikumpulkan untuk pihak lain (kelompok lain, penjual, penggalangan bantuan) beserta penerusannya — masing-masing sebagai transaksi biasa dengan tag `Titipan`, supaya laporan menunjukkan dengan jelas apa yang masuk untuk pihak lain itu dan apa yang sudah diteruskan.
- **Saldo tidak mengecualikannya.** Selama uangnya masih ada di dompet, uang itu memang ada di dompet, jadi ikut terhitung — prinsip §6 "satu saldo riil yang tergabung, dipisahkan secara makna, bukan dalam kantong yang terpisah-pisah" berlaku di sini juga. Uruni tidak mencatat setoran ke atas sebagai utang yang belum dibayar dan tidak punya angka "tersedia" yang kedua; setoran itu jadi pengeluaran biasa pada hari ia dibayarkan. (Direvisi 2026-08-12; lihat [ADR-024](./ADR/024-schema-conventions.md).)

### 7.7 Saldo & layar utama
- Layar utama menampilkan: total saldo saat ini, saldo untuk tiap lokasi, dan **status rekonsiliasi**: "cocok" atau "selisih RpX — cek?".
- Rincian opsional menurut pos.
- **Yang masih harus dibayar ke anggota** yang menalangi (talangan yang belum dibayar atau diputihkan), sebagai satu total, hanya jika lebih dari nol. Uang itu masih termasuk dalam saldo, jadi selama masih ada talangan, kartu saldo utama menampilkan **dana yang tersedia** (*Dana tersedia*: saldo dikurangi talangan, bisa minus bila utangnya lebih besar) dan di bawahnya asal angkanya: uang yang ada (*Saldo kas*, yang dihitung saat cek kas) dan total talangan (*Talangan*), yang ketukannya membuka daftar talangan yang belum dibayar. Tanpa talangan, kartu itu hanya menampilkan saldo. Laporan publik dan PDF-nya menampilkan pembagian yang sama. Ini bukan "angka tersedia yang kedua" yang ditolak §7.6 untuk setoran ke atas: setoran itu belum menjadi utang kepada siapa pun, sedangkan talangan adalah utang kepada anggota yang namanya tercatat. (Direvisi 2026-11-19, #836: sebagai baris di bawah saldo per pos, letaknya terlalu jauh dari saldo untuk mencegah saldo terbaca bisa dipakai seluruhnya.)
- **Arus kas:** uang masuk dan uang keluar bulan berjalan, dua angka di bagian tersendiri di atas aktivitas terbaru - tanpa grafik, tanpa perbandingan ([ADR-038](./ADR/038-the-month-as-a-balance-walk.md)).

### 7.8 Rekonsiliasi (inti dari produk)
- Alur "rekonsiliasi" yang bisa dijalankan bendahara kapan saja: ia memasukkan jumlah uang *yang sebenarnya* ada di tiap lokasi yang masih aktif — tunai yang ia hitung sendiri, saldo kas yang ditunjukkan bank — lalu Uruni membandingkan masing-masing dengan angka yang tercatat. Lokasi yang sudah dinonaktifkan tidak ditanyakan.
- Jika cocok: konfirmasi kecil yang memuaskan.
- Jika berbeda: tampilkan selisih per lokasi, daftarkan transaksi terbaru untuk membantunya menemukan entri yang hilang/terganda, lalu izinkan ia menambahkan transaksi yang hilang atau memposting **penyesuaian** bercatatan untuk merapikannya. Setiap rekonsiliasi disimpan sebagai snapshot.
- (Pertimbangan ke depan, bukan v1: mendorong penggunaan rekening kas khusus non-pribadi untuk menghilangkan percampuran dari sumbernya.)

### 7.9 Laporan publik yang bisa dibagikan
- Server menyediakan **halaman laporan publik hanya-baca** pada tautan yang stabil dan sulit ditebak. Bendahara membagikan tautannya sekali saja; tautan tetap berlaku selama umur aplikasi (tanpa perlu diganti).
- Siapa pun yang punya tautan bisa membukanya tanpa login.
- Halaman menampilkan **semuanya secara bawaan** dan menyediakan **filter** (bulan, pos, anggota, status iuran) agar pemirsa publik mudah menelusuri data. Transaksinya **dikelompokkan per jenis** - uang masuk, uang keluar, dan lainnya - masing-masing sisi dengan subtotalnya, atau **per bulan**, sama di halaman maupun di PDF ([ADR-049](./ADR/049-the-reports-period-and-grouping.md)).
- Pengaman: slug acak yang panjang + `noindex` agar tidak terindeks mesin pencari; ada opsi **"buat ulang tautan"** sebagai jalan darurat bila tautan bocor (tidak diperlukan dalam pemakaian normal). Konsekuensi yang diterima: karena semuanya ditampilkan, URL publik menampakkan nama anggota dan status pembayaran — dapat diterima mengingat niat transparansi bendahara dan rendahnya sensitivitas data.
- Ini halaman bersama, bukan portal anggota — tanpa akun, tanpa login anggota.
- Satu bulan per tampilan, dipilih di bagian paling atas - atau rentang tanggal, dari satu hari ke hari lain, dengan setiap angka per hari terakhirnya ([ADR-049](./ADR/049-the-reports-period-and-grouping.md)): bagian atas memuat saldo, cek kas terakhir, saldo per pos (tidak per lokasi), dan yang masih harus dibayar ke anggota - totalnya, dan per talangan (anggota, tanggal ditalangi, pos, nominal) - masing-masing **per akhir bulan itu** - atau per hari ini untuk bulan yang sedang berjalan, ditandai "bulan berjalan" - lalu bulan itu sebagai alur dari saldo awal bulannya, lewat uang masuk, uang keluar, dan penyesuaian, sampai saldo akhir bulannya ([ADR-038](./ADR/038-the-month-as-a-balance-walk.md)), transaksi bulan itu, status iurannya (tanpa hitungan tunggakan) yang diawali status tiap anggota hingga dua belas bulan sampai bulan itu ([ADR-044](./ADR/044-twelve-months-of-dues.md)), dan amplopnya. Foto nota hanya ditandai, tidak ditampilkan. Tautan ditampilkan, disalin, dan dibuat ulang dari Pengaturan. ([ADR-035](./ADR/035-public-report.md), [ADR-037](./ADR/037-report-shows-the-month-as-it-ended.md))
- **PDF bulanan** dari laporan yang sama - atau dari rentang tanggal yang ditampilkan - bisa diunduh dari halaman dan dari Pengaturan, untuk dicetak atau dikirim ke grup. (Ditambahkan 2026-10-02.)

### 7.10 Cadangan / ekspor
- **Berkas cadangan seluruh data** (kanonik: data sebagai JSON beserta semua foto nota) yang dapat diunduh bendahara kapan saja, dan **dipulihkan dari dalam aplikasi** — tanpa perlu akses ke server. **Workbook Excel** ditawarkan sebagai format sekunder yang mudah dibaca manusia (belum tentu bisa diimpor kembali).
- **Cadangan harian otomatis di server**, menyimpan beberapa perubahan terakhir, tampil di aplikasi dan bisa dipulihkan dari sana. Pemulihan selalu menyimpan keadaan saat ini lebih dulu, jadi pemulihan itu sendiri bisa dibatalkan.
- **Cadangan di luar server yang opsional, diatur dari dalam aplikasi** (dibalik 2026-12-13, [ADR-053](./ADR/053-off-site-backups-to-s3.md)): bendahara bisa mengarahkan Uruni ke bucket S3 miliknya sendiri di Pengaturan, lalu setiap cadangan harian, dan setiap cadangan yang dia buat dengan *Cadangkan sekarang* ([ADR-056](./ADR/056-one-backup-button-and-a-bucket-that-never-goes-stale.md)), dikirim ke sana, **dienkripsi dengan passphrase yang hanya dia pegang**, dalam format `age` yang terbuka, sehingga disk yang rusak atau server yang terhapus tidak lagi membawa cadangannya serta, dan berkasnya bisa dibuka tanpa Uruni — tanpa cron atau pekerjaan shell di host. Uruni mencoba lagi sendiri sampai bucket memuat semuanya, menampilkan cadangan di luar server yang terakhir berhasil, dan bisa memulihkan dari bucket di aplikasi. Uruni tidak pernah menghapus cadangan di bucket (aturan kedaluwarsa milik bucket yang membersihkannya). Passphrase yang hilang tidak bisa dipulihkan. Tidak ada yang dikirim sebelum dia mengaktifkannya.
- **Email opsional tentang cadangan, dan cadangan lewat email** (dibalik 2026-12-24, [ADR-058](./ADR/058-backup-alerts-and-backups-by-mail.md); dihapus 2026-09-28), hanya kalau pengelola server sudah mengatur server email. Bendahara dikabari lewat email saat data dipulihkan, dan saat cadangan di luar server gagal selama sehari. Dia juga bisa menerima cadangan terbaru di alamat emailnya sendiri, setiap hari, setiap minggu, atau saat itu juga, **selalu dikunci dengan frasa sandinya**, dan hanya kalau ada perubahan. Cadangan yang terlalu besar untuk dilampirkan hanya dikabarkan. Email tidak pernah berisi pengingat (§4).

## 8. Kebutuhan non-fungsional

- **Keandalan & cadangan:** server adalah satu-satunya sumber kebenaran; kehilangan ponsel tidak menghilangkan apa pun. Cadangan berupa **ekspor JSON seluruh data** (kanonik, bisa dipulihkan lewat impor), dengan **workbook Excel** opsional sebagai format sekunder, ditambah **cadangan harian otomatis di sisi server** yang bisa dipulihkan di aplikasi (lihat 7.10).
- **Bisa di-self-host:** **image Docker siap pakai + templat `docker compose`** dengan konfigurasi minimal; host cukup menarik image, tidak perlu meng-compile. Sertakan TLS/reverse-proxy (mis. Caddy) karena tautan laporan publik butuh HTTPS. Kemudahan pemasangan (deployment UX) inilah penentu hidup-mati bagi siapa pun yang tak punya pendamping teknis.
- **Autentikasi:** **autentikasi lokal** untuk satu bendahara di v1 — mandiri, tanpa penyedia identitas eksternal yang perlu dikonfigurasi per instans. OIDC/OAuth opsional bisa menyusul. Halaman laporan publik (7.9) sengaja tanpa autentikasi.
- **Minimalkan data:** kumpulkan hanya yang dibutuhkan tugas (nama, nominal, tanggal, catatan). Tidak perlu info kontak anggota.
- **Platform klien: PWA** — bisa dipasang ke layar utama, tanpa app store (sekaligus melenyapkan nuansa lisensi app-store sebelumnya). Membutuhkan koneksi aktif untuk berfungsi (lihat 7.2).
- **Lisensi:** AGPL-3.0 (klausul jaringan menjaga setiap instans yang dimodifikasi dan di-host tetap terbuka).
- **Pelokalan:** Bahasa Indonesia lebih dulu; format IDR/Rupiah; salinan yang hangat dan manusiawi sesuai nada merek.

## 9. Kriteria keberhasilan

- Bendahara menjadikan Uruni sebagai catatan **satu-satunya** dan berhenti membuka laptop/spreadsheet.
- Rekonsiliasi bulanannya selesai cepat dan **selisih yang tak terjelaskan menurun mendekati nol**.
- Mencatat transaksi hanya butuh beberapa detik, di ponsel, saat itu juga.
- Ia merasakan hal yang ia inginkan: lebih sedikit yang harus dipikirkan.

## 10. Pertanyaan terbuka

**Diputuskan 2026-08-08:** deployment = image Docker siap pakai + `docker compose` (dengan TLS) · cadangan = ekspor JSON manual (+ Excel opsional), ditambah cadangan terjadwal di sisi server dan pengiriman email opsional (*email dihapus dan cadangan harian jadi bawaan 2026-09-28, email kembali 2026-12-24 khusus untuk cadangan, lihat 7.10*) · autentikasi = autentikasi lokal (OIDC menyusul) · platform = PWA · offline = aplikasi tidak tersedia saat terputus (tanpa antrean) · laporan publik = menampilkan semuanya dengan filter (menerima penampakan nama/status pembayaran) · rekening kas khusus = ditunda · cakupan persona = n=1 diterima.

Tidak ada lagi pertanyaan terbuka di tingkat produk. Keputusan tingkat implementasi (stack, basis data, framework) dilacak terpisah — lihat `Tech-Design.md` (akan dibuat).

## 11. Di luar cakupan / kemungkinan ke depan

Aplikasi untuk anggota, banyak bendahara/peran, pelaporan yang lebih kaya, tampilan "uang ini menjadi apa" yang bernuansa emosional (nilai tambah, ditunda), panduan rekening khusus, persona tambahan (RT/kelompok besar), serta memindahkan pembayaran iuran yang sudah tercatat ke anggota lain dalam satu langkah (saat ini: dibalik dulu, lalu dicatat ulang atas nama anggota yang benar).
