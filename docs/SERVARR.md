# Sonarr, Radarr and Whisparr, page by page

This compares the pages for movies, TV, anime and adult with Sonarr 4.0.20 and Radarr 7.1.2. Both were run from their official builds, and every page, menu and dialog that opens without a download program was read.
Whisparr could not be run here. Its second version is built on Sonarr and its third on Radarr, so the same pages were used for it, plus studios and performers.

"Added" means it was missing and came with this comparison. "Had it" means it was there before. Downloads, indexers, history and the block list are compared separately.

## The list of titles

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Posters, overview and table, with chosen columns | Added | Following, View. The browser remembers it. |
| Sort by title, year, network or studio, profile, next and previous airing, dates in cinemas, online and on disc, added, seasons, episodes, size, path, rating, tags and more | Added | Following, 33 ways, in both directions |
| Filter on monitored, missing, cutoff unmet, continuing, ended | Added | Following, Filter |
| No match | Added | Following, Filter, or the page In your libraries |
| Duplicates | Added | Following, Filter. The copies are compared under Settings, Duplicates. |
| Custom filters | Added | Following, Filter, Make a filter. All fields that can be sorted on, met by all or by any rule |
| Totals under the list | Added | Following |
| Update all, search all, RSS sync | Added | Following: Refresh, Find missing, Check sources |
| Popularity, number of votes and keywords | Left out | The details services used here are not asked for them. |

## Many titles at once

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Select titles, all of them, or a range with Shift | Added | Following, Select |
| Edit monitoring, profile, series type, season folder, minimum availability | Added | Select, Edit |
| Set tags: add and remove | Added | Select, Tags |
| Update monitoring: all, missing, existing, future, first, latest, pilot, none | Added | Select, What to follow |
| Rename files, with a preview | Added | Select, Rename files. Every file can be left out, and the rename can be undone. |
| Change the root folder and move the files | Added | Select, Move folders. Shows what would move, and can be undone. |
| Delete, with files, with or without the import list exclusion | Added | Select, Remove. Files go to the recycle bin. |

## One title

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Automatic and interactive search for the title and for a season | Had it | Title page |
| Automatic search for one episode, also when it is not followed | Added | Title page, Find |
| Interactive search with filters | Added | Filter by quality, source, torrents or Usenet, whole seasons, and words |
| Correct a wrong match | Added | Title page, Wrong match? In the other apps the title has to be deleted and added again. |
| Refresh and scan | Had it | Title page, Refresh |
| Preview rename for the title or one season | Added | Title page, Rename files |
| Manage episodes: change the quality, languages, release group, and which episode a file is | Added | Title page, Files |
| Edit movie file: quality, proper, languages, edition, release group | Added | Title page, Files |
| Delete several files | Added | Title page, Files |
| Monitoring presets | Added | Title page, Follow |
| Season folder, minimum availability, path, root folder | Added | Title page, Change |
| Details of the sound, picture and subtitles of a file | Added | Title page, Files |
| Previous and next title, links to the details services, expand all | Added | Title page |

## Adding

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Add new, with every option | Had it | Add. Pilot only, season folders and minimum availability were added. |
| Library import of a root folder | Added | In your libraries. Follows what is there, one by one or all at once, and looks up what has no match. |
| Collections, with the missing movies | Added | Collections. Follow one or all, and let new ones be added. |
| Import lists and exclusions | Had it | Settings, Import lists |

## Wanted and calendar

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Missing and cutoff unmet | Had it | Wanted |
| Search all, search selected, unmonitor selected, filter, sort | Added | Wanted |
| Month, week and agenda | Added | Calendar |
| Filter, legend, search for missing | Added | Calendar |
| iCal feed | Added | Calendar, Use in a calendar app |
| Day and forecast views, and colour options | Left out | The list view shows the same. |

## Quality, names and tags

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Quality profiles, cutoff, upgrades, custom format scores | Had it | Settings, Quality |
| Group qualities, clone a profile | Added | Settings, Quality |
| Quality definitions: smallest and largest size | Added | Settings, Quality, Size limits. There is no preferred size. |
| Custom formats | Had it | Settings, Quality |
| Import, export and clone custom formats | Added | Reads what Sonarr, Radarr and TRaSH Guides export. Exports are made for Video Plus. |
| Test parsing | Added | Settings, Quality, Try a release name |
| Naming patterns with an example | Had it | Settings, Downloads and imports |
| Colon replacement, illegal characters, multi-episode style, specials folder, list of tokens | Added | Settings, Downloads and imports |
| Root folders with their free space | Added | Following, Folders and free space |
| Tags: see where they are used, rename, remove | Added | Settings, Tags |
| Auto tagging | Added | Settings, Tags |
| Delay and release profiles | Had it | Settings, Quality |

## Sorting files

| In Sonarr and Radarr | Video Plus | Where |
|---|---|---|
| Manual import of a folder, with a choice of title, season and episode | Added | Sort. The preview was there, and now each file can be corrected. |
| Undo | Had it | Sort, Earlier sorts. The other apps have none. |

## Whisparr

| In Whisparr | Video Plus | Where |
|---|---|---|
| Studios as series, scenes as episodes | Had it | Add, Adult |
| Performers | Added | Add, Adult. A performer is followed like a studio. |

Every page above also works for adult libraries. They only show when the adult area is open.

## Limits

- Performers were tested with a stand-in for StashDB, not with the real one.
- Folders of titles only move between folders of the same library.
- Kinds whose files are sets, such as albums, can't be moved with Move folders.
- Saved filters work in the browser. Lists of several thousand titles are sorted and filtered there too.
