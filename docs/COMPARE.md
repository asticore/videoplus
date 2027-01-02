# Plex, Lidarr and the other apps, page by page

This compares Video Plus with the apps people use for libraries, music, books, games, photos, YouTube and live TV. Movies, TV, anime and adult management are in [SERVARR.md](SERVARR.md).

What was looked at: the web apps of Plex, Lidarr, Pinchflat and PhotoPrism were run and read page by page. Audiobookshelf, Kavita, RomM and Dispatcharr were read from their public source and texts.

- **Added** means it was missing and came with this comparison.
- **Had it** means it was there before.
- **Left out** and **Missing** say what Video Plus does not do.

## Plex: library pages

| In Plex | Video Plus | Where |
|---|---|---|
| Filter on genre, year, decade, rating, studio, country, actor, director, writer, resolution, codec, HDR, languages, collection, label | Added | Library, Filters. Every field can be "is" or "is not", and more or less than a number |
| Advanced filters with several rules, met by all or by any | Added | Library, Filters |
| Unmatched and duplicates | Added | Library, Filters |
| Not watched, in progress | Had it | Library, Filters |
| Files added, size, bitrate, missing details, missing poster | Added | Library, Filters |
| Sort by title, year, released, added, last watched, ratings, length, resolution, bitrate, size, plays, random | Added | Library, Sort by, in both directions |
| Jump to a letter | Added | Library, the letters beside the list |
| Posters, details and list views, and the size of posters | Added | Library, View |
| Movies, shows, seasons or episodes of one library | Added | Library, at the top |
| Smart collections and smart playlists | Added | Library, Save as list. The list follows the filters |
| Choose many titles, also with Shift, or all that match | Added | Library, Choose |
| Mark many as watched or not watched, add many to a list | Added | Choose |
| Edit many: genres, labels, studios, collections, content rating, year | Added | Choose, Edit |
| Refresh details, analyse, match again for many | Added | Choose, Refresh details and Match again |
| Fix match and unmatch for one title | Had it | Title page, Fix match |
| Edit title, sort title, original title, tagline, release date, studio, content rating, posters and backgrounds | Added the missing fields | Title page, Edit |
| Cast, writers, producers, studios and countries on the page of a title | Added | Title page |
| Rename files | Added. Plex cannot do this | Choose, Rename files. Shows every new name first, and can be undone |
| Delete many | Added | Choose, Remove files. Shows the files first, and they can be restored from Settings, Duplicates |
| Folder view | Missing | |

## Plex: everything else

| In Plex | Video Plus | Where |
|---|---|---|
| Home page with Continue watching, recently added and recommendations | Had it | Home |
| Watchlist, playlists, collections, ratings | Had it | Lists |
| Skip intros and credits, chapters, speed, versions, subtitles search | Had it | Player |
| Trailers, extras and theme music | Had it | Title page |
| Converting while watching, with a graphics card where there is one, and HDR to SDR | Had it | Settings, Streaming |
| Downloads for offline | Had it | Title page, and the Android app |
| Watch together, casting, DLNA | Had it | Not yet tried on real devices |
| Live TV, guide and recording, with advert marks | Had it | Live TV |
| Lyrics and playback without gaps | Had it | Music |
| Who is watching, history and statistics | Had it | Settings |
| Accounts, profiles, age limits, access to each library, invitations | Had it | Settings, People and Library access |
| Webhooks, encrypted connections, remote access | Had it | Settings |
| A limit on video quality for each account | Had it | Settings, People |
| A limit on how many streams an account may have open | Missing | |
| iPhone, iPad and TV apps of its own | Missing | The web app can be installed on the home screen. Jellyfin apps can connect |
| Sonic analysis, radio and mixes | Missing | |
| Movies and shows streamed by Plex itself, and Discover | Left out | Video Plus only shows your own things |
| Voice control | Added | Alexa through a private skill, Android through "play … on Video Plus", anything else through a web request. Not tried on real devices. Google speakers cannot take spoken titles. |

## Lidarr: music

| In Lidarr | Video Plus | Where |
|---|---|---|
| Artists and albums as posters or a list, sorted and filtered | Added | Music: artists, albums and songs have the same filters, sorting and lists as movies |
| Custom filters | Added | Music, Filters, Save as list |
| No match, no cover, no year, duplicates | Added | Music, Filters |
| Mass editor | Added | Music, Choose |
| Match an album by hand, with a search | Had it | Album, Fix match |
| Match many again | Added | Music, Choose, Match again |
| Preview rename, for an artist or many | Added | Music, Choose, Rename files |
| Preview retag: write the right tags into the files | Added | Music, Choose, Write tags. For MP3 and FLAC. Can be undone, which Lidarr can not |
| Follow artists, wanted, cutoff, quality, metadata profile (albums, EPs, live and so on) | Had it | Following, and Settings, Music |
| Unmapped files | Added | Music, Filters, No match |
| Tags for M4A, Ogg and Opus files | Missing | |
| Choosing which release of an album is meant, such as a deluxe edition | Missing | |

## Kavita and Audiobookshelf: books, comics and audiobooks

| In those apps | Video Plus | Where |
|---|---|---|
| Sort by title, author, series, added, released, last read, pages or length | Added | Books, Sort by |
| Filter on author, series, genre, tag, language, publisher, format, read, reading, without an author | Added | Books, Filters |
| Smart filters | Added | Books, Save as list |
| Edit, rename and mark many at once | Added | Books, Choose |
| Reader for EPUB, PDF and comics, keeping your place, sleep timer, chapters, speed | Had it | Books |
| Other reading apps (OPDS) and sending to devices | Had it | Books |
| Fetch details online for books | Missing | Details come from the files and the files beside them |
| Bookmarks, annotations and reading goals | Missing | |

## RomM: games

| In RomM | Video Plus | Where |
|---|---|---|
| Filter on platform, genre, region, match, favourite, duplicates, missing files, saves | Added | Games, Filters |
| Sort by name, release, rating, size, added, last played, random | Added | Games, Sort by |
| Smart collections | Added | Games, Save as list |
| Match again, edit and remove many | Added | Games, Choose |
| Play in the browser, save states, covers and details from IGDB | Had it | Games |
| Rename files | Left out | Disc files name each other, and covers are found by file name |
| Achievements, and a page to manage firmware (files in a folder named bios are used) | Missing | |

## PhotoPrism and Synology Photos: photos

| In those apps | Video Plus | Where |
|---|---|---|
| Timeline, map, albums, automatic albums, people, places, similar photos, bin, sharing, backup | Had it | Photos |
| Filter on camera and dates | Added | Photos, More filters |
| Review: photos without a real date, a place, an album or a description, or that cannot be shown | Added | Photos, More filters |
| Change the date, place and description of many | Had it | Photos, choose photos |
| Search in plain language | Had it | Photos |
| Filter on lens, colour and ISO | Missing | |

## Pinchflat: YouTube

| In Pinchflat | Video Plus | Where |
|---|---|---|
| Follow channels and playlists, quality, sound only, subtitles, chapters, keep the last ones | Had it | YouTube, a channel, Download and sharing rules |
| Only videos with certain words in the title, or never with them | Added | YouTube, a channel, Download and sharing rules |
| Skip Shorts | Added | The same place |
| Only videos from a date on | Added | The same place |
| Search, filter and sort videos | Added | YouTube |
| Download or mark many at once | Added | YouTube, Choose videos |
| Patterns for file names | Missing | Files are named by title and id, in a folder for each channel |
| Older videos of a channel | Missing | YouTube's feed lists the newest 15. Single videos can be added by address |

## Dispatcharr: live TV

| In Dispatcharr | Video Plus | Where |
|---|---|---|
| Channel lists, tuners, guides, groups, sharing as M3U, XMLTV and HDHomeRun | Had it | Live TV, Sources and Sharing |
| Find and join duplicates, hide, move and check channels | Had it | Live TV, Edit channels |
| Number many channels from a start | Added | Choose channels, Number |
| Match the guide again for chosen channels | Added | Choose channels, Match guide again |
| Take logos from the list again | Added | Choose channels, Reset logos |
| Show only channels without a guide, without a logo, hidden, not working, or with a guide chosen by hand | Added | Edit channels, Show |
| Recording rules for series, words, days and times | Had it | Live TV, Recordings |
| Rules that rename channels by pattern | Missing | |
| Statistics for every open stream | Missing | |

## Limits

- Files on other joined computers cannot be renamed or get new tags. Only those on the main server can.
- No app was compared with a real, large library of someone. The apps ran with small test libraries.
