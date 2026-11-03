@echo off
cd /d "C:\Users\nasroht\Documents\Projects GH\calendar-sync"
bin\calsync.exe -sync -start-date today -days 180 >> calsync.log 2>&1
