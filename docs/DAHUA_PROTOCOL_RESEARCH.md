# HealthyDVR — исследование протоколов Dahua

Дата: 2026-12-08. Ветка test, версия 0.1.3.
Цель: самостоятельный клиент для авторизованного доступа к собственным DVR/NVR, без ActiveX, DLL производителя и отдельного проброса дополнительных портов.

## 1. Источники и степень подтверждения

- Два исходных HAR (56 и 234 запроса), исходный PCAPNG (110 882 пакета), установщик webplugin.exe, архив установленного webrec; исследование статическое, DLL не запускались.
- Из PCAP восстановлены JS-ресурсы: vendors~project.e4a3d285.chunk.js, project.acbe04ff.chunk.js, /module/keepAlive.worker.js. HAR не содержал полных тел двух крупных JS.
- Логи HealthyDVR 0.1.0–0.1.2 (logs6–logs9), отчёты владельца о живом видео, индексах и коротком архивном клипе.
- Модель, подтверждённая RPC: DHI-NVR4116HS-4KS3, 16 каналов. Версия штатного плагина 5.1.412650.0. Данные не обобщать на все прошивки Dahua.
- В репозиторий не помещать исходные HAR, PCAP, DLL, видеозаписи, реальные адреса, логины, пароли, хеши авторизации, идентификаторы сессий или токены. Все примеры ниже синтетические.
- «Подтверждено» означает наблюдение в захвате или тесте владельца; «найдено в JS» означает реализацию производителя, а не обязательно проверенный обмен нашего клиента. «Гипотеза» не считается фактом.

## 2. Сетевые транспорты

На проверенном NVR управление, браузерный WebSocket и TCP-соединения штатного плагина проходили через один внешний веб-порт (8081 в тесте). Он задаётся пользователем в адресе. Все медиатранспорты, реализованные HealthyDVR, используют TCP; RTP Hikvision инкапсулирован в TCP, XAV Dahua — в WebSocket поверх TCP. RTSP/UDP отдельно не реализованы.

Внутренний HTTP Host у браузерного XAV использует имя/IP из URL WebSocket и константу :8086. Это непосредственно видно в функции формирования запросов в vendors~project.e4a3d285.chunk.js и в исходных WS-пакетах PLAY/STOP. Внешнее соединение при этом остаётся на 8081. Не открывать и не пробрасывать 8086 для HealthyDVR. Не доказано, что 8086 является настраиваемым или вообще доступным сетевым портом внутреннего сервиса; возможна виртуальная маршрутизация внутри NVR. Константа характерна для исследованной версии JS.

## 3. JSON-RPC

POST /RPC2_Login, global.login: первый запрос с пустым password, userName и clientType Web3.0; ответ challenge realm, random, encryption Default, session. Второй запрос использует:
H1 = uppercase(hex(MD5(user + ":" + realm + ":" + password)))
H2 = uppercase(hex(MD5(user + ":" + random + ":" + H1)))
password=H2, authorityType=Default, passwordType=Default, session из challenge.
Успех проверен на реальном NVR. Другие схемы encryption не реализованы; не перебирать пароли и не повторять отклонённую авторизацию.

POST /RPC2, id, session, method, params и object при необходимости. Cookie WebClientHttpSessionID. Поддержание RPC-сессии global.keepAlive каждые 25 с в HealthyDVR (в исходном login указан интервал 60 с), params timeout=300, active=true. Выход global.logout. LogicDeviceManager.getVideoInputChannels -> params.channelCountInfo.CurTotal; magicBox.getDeviceType -> params.type. WebInit.getCaps и configManager.getConfig наблюдались в HAR.

## 4. Живой XAV

Внешний WS /httpprivateoverwebsocket, RFC 6455 handshake, binary messages, маскировка клиентских сообщений. Внутренний HTTP:
GET /live/realmonitor.xav?channel=1&subtype=1&method=0 HTTP/1.1
Accept-Sdp: Private
Connection: keep-alive
Cseq: 0
Host: 192.0.2.10:8086
Range: npt=0.000000-

channel в XAV начинается с 1, subtype 0 main, 1 sub. В ответ 401 с Digest realm/nonce; повтор PLAY Cseq 1 с Authorization. В изученном варианте Digest без qop, HA1=lowercase MD5(user:realm:password), HA2=MD5(GET:uri), response=MD5(HA1:nonce:HA2), uri без добавленного method. Это отличается от RPC Default login. Успех 200, Content-Type video/x-xav, Private-Type application/sdp, Private-Length, Cseq, Session-Id, KeepLive-Time: 60. Внешний WebSocket не закрывать из-за внутреннего Connection: close.

### 4.1. Штатный media keepalive и STOP

В восстановленном vendors JS enum PLAY=0, PAUSE=1, KEEP_LIVE=2, STOP=3. Worker /module/keepAlive.worker.js вызывает postMessage(1) по рекурсивному таймеру 40000 мс; обработчик в основном JS формирует KEEP_LIVE. Функция формирования запроса для 1/2/3 посылает минимальный GET без Accept-Sdp, Range и Authorization. Пример (CRLF, пустая строка):
GET /live/realmonitor.xav?channel=1&subtype=1&method=2 HTTP/1.1
Connection: keep-alive
Cseq: 2
Host: 192.0.2.10:8086

Cseq следующего запроса = Cseq ответа + 1. В PCAP реально видны PLAY 0/1 и STOP 2 (method=3), но просмотр завершён раньше 40 с, так что фактический ответ на method=2 не записан. Метод 2 подтверждён JS, не сетевым ответом; это ключевой тест 0.1.3. KeepLive-Time=60 в ответе PLAY. HealthyDVR логирует dahua.media.keepalive_sent/reply/unanswered/failed, status, Cseq, matched. При отсутствии ответа не считать keepalive успешным; повторить тот же Cseq на следующем тике. Отрицательный ответ с совпавшим Cseq приводит к переподключению. STOP best effort при остановке пользователем, затем закрытие сокета. Не отправлять стандартные WS Ping по таймеру: опыт 0.1.1 отрицательный. Ответ на входящий Ping допустим.

### 4.2. Медиаданные

XAV: 6 байт внешнего заголовка: '$' (0x24), байт канала, uint32 BE длина payload, затем полный кадр DHAV. Поддерживать фрагментацию/склейку сообщений. Проверять начало DHAV, конец dhav + uint32 LE длина полного кадра. FFmpeg demuxer dhav, без DLL. Из исходного WS извлечено 171/171 корректных кадров, H.265 704x576. Main на тестовом NVR H.265 2560x1440; sub 704x576, примерно 15 fps. FFmpeg может выдавать Unknown type: B8, skipping rest of header; не портить исходные данные, ограничивать повторы лога.

DHAV type offset 4: 0xfc/0xfd видео, 0xf0 аудио. A-law mono 8000 Hz обнаружен в исходном capture и логах; подтверждённый заголовок расширения 83 01 0e 02 в offset 24, длина расширения frame[22], payload [24+ext:len-8]. Не декодировать другие типы как A-law. В 0.1.1 живой звук экспериментален. Смысл отдельных подтипов video и IDR/CRA/SPS/PPS/VPS для безопасного сброса GOP требует проверки; не выбрасывать произвольные зависимые кадры.

## 5. Архив

Календарь: workDirectory.factory.instance(name="/"), workDirectory.getBitmapEx, condition Year Month Channel Types=[] Events=["*"]. Channel RPC zero-based. bitmap 510 = биты 1–8; интерпретация day N -> bit N, сверить для других прошивок.

Интервалы: mediaFileFind.factory.create -> object; mediaFileFind.findFile(condition StartTime/EndTime YYYY-MM-DD HH:MM:SS, Channel zero-based, Events=["*"], Flags=null, Types=["dav"], VideoStream="Main"); mediaFileFind.findNextFile(count=1024), затем mediaFileFind.close. Found, Infos, Channel, StartTime, EndTime, Events, FilePath; FilePath присутствует в исходных ответах, текущий адаптер не хранит его. В HAR 16 циклов, 86–290 записей в отдельных ответах. Время считать настенными часами NVR (UTC-like представление в существующем UI); реальный timezone/DST и абсолютное время кадров не доказаны.

### 5.1. Проверенный HTTP CGI

GET /cgi-bin/loadfile.cgi?action=startLoad&channel=1&startTime=YYYY-MM-DD%20HH%3AMM%3ASS&endTime=...
Канал CGI one-based; HTTP Digest MD5 без qop или qop=auth; не передавать пароль в URL/аргументах FFmpeg; не следовать redirect. Ожидается HTTP 200 и DHAV. Ограничение 32 МиБ/клип; FFmpeg -f dhav, видео JPEG с относительными PTS. В 0.1.2 владелец получил 73 кадра за 5 с, 14.59 fps, 1.88 МиБ. Повторные запросы 12:00:00 давали 400; в HAR этот момент не входит в запись. Успех в 12:28:52, начало реального интервала до 12:29:06. Это не доказательство необходимости миллисекунд или обязательного совпадения начала файла. Требуется контрольный тест произвольного времени внутри интервала, например +3 с. В 0.1.3 общий таймлайн ограничивает клипы отдельными исходными интервалами, а не склеенными соседними файлами; видео-only, без экспорта и поиска крайних дат.

### 5.2. Альтернативный штатный WS VOD (пока не реализован)

В project.acbe04ff.chunk.js найден /vod/playback.xav/<FilePath> через тот же внешний WS. Опции playback=true, range, speed; для скачивания actionType=download. В общем JS Range: npt=<offset>- и Speed при PLAY; PAUSE=1, KEEP_LIVE=2, STOP=3. Употребляется FilePath из RPC результата; уточнить экранирование пути, семантику Range, время и конец файла на реальном устройстве. Не подменять подтверждённый CGI этим транспортом до отдельной проверки.

## 6. Проприетарный бинарный SDK плагина

В TCP-соединениях плагина внешняя рамка: 32 байта заголовка, первый байт BB, uint32 LE длина payload offset 4, далее данные DAV. Крупные кадры DHAV могут пересекать границы внешних пакетов; сначала снять внешнюю рамку, потом собирать DHAV. В восьми потоках без обнаруженных пропусков TCP извлечено 2234 корректных кадра; FFmpeg распознал HEVC 2560x1440 и G.711 A-law 8000 Hz mono, 20 кадров декодированы без ошибок. Не путать этот транспорт с 6-байтовым XAV.
В управляющем обмене найдены строки Dahua.Device.Network.PlayBack.General / Stop / CtlSpeed, ControlConnection.Passive / AckSubChannel. Полный handshake и создание медийной сессии ещё не воспроизведены. Содержимое установленного плагина: netsdk.dll, play.dll, MediaSvr.dll, SedProtocolClient.dll, WebSocketServer23420.exe, dllmavhevcdec.dll, dllmavh264dec.dll. Экспорты/строки SDK: CLIENT_RealPlayEx, CLIENT_PlayBackByTimeEx, CLIENT_PlayBackControlDirection, CLIENT_SetAutoReconnect, CLIENT_SetConnectTime, CLIENT_SetNetworkParam; классы CPreviewReconnect, CMediaReconnect, CDvrChannelReconnect, CDownLoadReconnect; сообщения Heartbeat failed, Reconnect device timeout, Reconnect sub connection timeout. Имена указывают на возможности SDK, не доказывают точные алгоритмы. Установщик 32-bit NSIS; отдельно не распакован, установленная папка достаточна. Никаких бинарников производителя не включать в HealthyDVR.

## 7. История испытаний и открытые задачи

0.1.0: авторизация, 16 каналов и живое видео подтверждены владельцем, 12 успешных открытий потоков, 7683 кадра. EOF примерно 126–130 с. FFmpeg часто повторял B8 и пустые строки.
0.1.1: WS Ping каждые 20 с; 61 Ping, 0 Pong, 35 успешных RPC keepalive. Обрывы sub 43.2–44.7 с, после второго Ping; это корреляция, не доказанная причина. Автоповтор ограничен тремя попытками.
0.1.2: Ping убран, EOF/Windows TCP errors обработаны, capped backoff 1–30 с, независимый буфер 8 МиБ/256 кадров, watchdog декодера, -nostats. По logs9: 30 повторных подключений, все успешны, 13 EOF и 17 переполнений, 31669 кадров. EOF снова примерно 122–126 с. Переполнения достигали лимита кадров, не байтов; максимум 3.20 МиБ. Сетевой тайм-аут и перегрузка декодера — отдельные проблемы. Не считать CPU причиной всех EOF.
0.1.3: vendor keepalive, STOP, Cseq и общий таймлайн. Проверить на настоящем NVR: 1 sub-поток >5 минут, затем 4 sub-потока >10 минут, затем main; журнал ответов method=2 и обрывы. Архив: выбрать существующий интервал, проверить начало, середину, конец, перемотку, паузы записи, несколько камер и смену даты. Проверить Hikvision на регрессии. Синтетические тесты проверяют формирование control request и Cseq, но не поведение прошивки.
Следующее: адаптивное снижение нагрузки/аппаратное декодирование с откатом, безопасное восстановление на ключевом кадре без закрытия медиасессии, разделение статистики перегрузки/сети, подтверждение абсолютного времени и archive audio, VOD fallback, поиск крайних дат и экспорт. Не считать эти возможности реализованными.

## 8. Owner tests of 0.1.3 and 0.1.4 changes

Owner logs10: 341 media keepalive sends, 338 HTTP 200 replies, no mismatched Cseq and no EOF reconnects; one sub stream stayed connected for 39 min, four sub streams at ~15 FPS. Thus method=2, Cseq and inner Host 8086 are confirmed on this model. The remaining 106 main stream reconnects were queue frame-limit overflows, not EOF; maximum 3.22 MiB below the 8 MiB limit. Owner confirmed live A-law audio channel 3. Archive: 80/102 clips decoded (7 canceled, 15 errors), 41/80 shorter than requested; observed 4.14 s of 5 s repeatedly. Owner reported mostly smooth playback with buffering and missing-frame errors, also buffering with Hikvision. No verified cause of short clips yet. In 0.1.4: opt-in strict live D3D11VA trial with CPU fallback, CPU thread and JPEG rate settings, bounded archive concurrency/retry, last-frame hold with explicit missing-frame message. Not yet hardware-tested. GOP resync without reopening network, native VOD, archive audio/export and boundary search remain open. No raw captures committed.

## 9. Owner logs11 (0.1.4), 2026-12-09

125 JSONL files, 3898 events, 20m40s. 70/70 media keepalive replies HTTP 200. 16 D3D11VA attempts failed initialization, 16 CPU fallbacks; no verified GPU frames. 27 decoder queue overflows, 26 reconnects. Archive 62 clip starts/55 ends, 7 errors (5 empty/incomplete DHAV, 1 cancellation, 1 HTTP 400). All 27 archive.index.error events were mediaFileFind.findFile rejected 285409284 (0x11030004) for 2026-12-09, a new day reported empty by owner. Calendar requests succeeded after month navigation. 0.1.5 checks independent bitmap on this exact error and returns [] only if that day is marked absent; other errors preserved. Initial calendar loaded independently of records. Real hardware verification pending.
